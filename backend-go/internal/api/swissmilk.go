package api

// Swissmilk recipes for what's at home: searched on request from "Was habe ich?", checked with the same matcher as the
// family's own recipes, photos passed through (spec 2026-11-01-swissmilk-search-design, swissmilk_api.py). Never the AI.

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/inbox"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/settings"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/swissmilk"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/useup"
)

const (
	// searchBudget is the whole search, all recipe pages included; what isn't there by then is left out.
	searchBudget = 15 * time.Second
	// photoBudget is a photo through the backend, at most.
	photoBudget = 10 * time.Second
	// searchParallel is how many recipe pages are fetched at once.
	searchParallel = 4
	// searchGap is how long one person waits between Swissmilk searches.
	searchGap = 5 * time.Second
)

// SwissmilkResult is schemas.SwissmilkResult: a Swissmilk recipe for what's at home; its photo comes through the app,
// never from Swissmilk directly.
type SwissmilkResult struct {
	Title   string   `json:"title"`
	URL     string   `json:"url"`
	Photo   *string  `json:"photo" nullable:"true"`
	Used    []string `json:"used"`
	Missing []string `json:"missing"`
	// The family's recipe from this Swissmilk recipe, or it's waiting in the inbox
	RecipeID *int64 `json:"recipe_id" nullable:"true"`
	Waiting  bool   `json:"waiting"`
}

// searchLimit is "one Swissmilk search per person in this time" (_take_turn).
type searchLimit struct {
	mu   sync.Mutex
	last map[int64]time.Time
}

// take says whether person id may search now; if so it is their turn from now on.
func (l *searchLimit) take(id int64, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil {
		l.last = map[int64]time.Time{}
	}
	if at, ok := l.last[id]; ok && now.Sub(at) < searchGap {
		return false
	}
	// Whoever waited long enough is forgotten
	for other, at := range l.last {
		if now.Sub(at) >= searchGap {
			delete(l.last, other)
		}
	}
	l.last[id] = now
	return true
}

// already is _already: the Swissmilk recipe numbers the family has as live recipes (the recipe's id), and those waiting
// in the inbox.
func (s *server) already(ctx context.Context, tx *q.Queries) (map[string]int64, map[string]bool, error) {
	live, err := tx.LiveRecipes(ctx)
	if err != nil {
		return nil, nil, err
	}
	have := map[string]int64{}
	for _, r := range live {
		if !r.SourceUrl.Valid {
			continue
		}
		if number, ok := swissmilk.RecipeID(r.SourceUrl.String); ok {
			if _, seen := have[number]; !seen {
				have[number] = r.ID
			}
		}
	}
	items, err := tx.OpenURLItems(ctx, openCutoff(s.Now()))
	if err != nil {
		return nil, nil, err
	}
	waiting := map[string]bool{}
	for _, item := range items {
		if item.Url.Valid {
			if number, ok := swissmilk.RecipeID(item.Url.String); ok {
				waiting[number] = true
			}
		}
	}
	return have, waiting, nil
}

func (s *server) registerSwissmilk() {
	tags := []string{"swissmilk"}

	loggedIn(s, huma.Operation{
		OperationID: "swissmilk_search", Method: http.MethodGet, Path: "/api/use-up/swissmilk", Tags: tags, Summary: "Search",
	}, func(ctx context.Context, in *haveQuery) (*struct{ Body []SwissmilkResult }, error) {
		if err := in.tooMany(); err != nil {
			return nil, err
		}
		typed := useup.TypedWords(in.Have)
		if len(typed) == 0 {
			return &struct{ Body []SwissmilkResult }{}, nil
		}
		if !s.searches.take(auth.FromContext(ctx).ID, s.Now()) {
			return nil, apierr.New(http.StatusTooManyRequests, "too_many_searches", nil)
		}
		budget := s.SwissmilkBudget
		if budget == 0 {
			budget = searchBudget
		}
		// One budget for everything: the search page, then the recipe pages; fetches end by it too
		parent := ctx
		ctx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		urls, err := s.searchLinks(ctx, typed)
		if err != nil {
			return nil, apierr.New(http.StatusBadGateway, "swissmilk_unreachable", nil)
		}
		drafts := s.readRecipes(ctx, urls)

		// The budget is spent on fetching; the database is read whatever is left of it
		tx := q.New(s.DB)
		set, err := settings.Get(parent, tx)
		if err != nil {
			return nil, err
		}
		have, waiting, err := s.already(parent, tx)
		if err != nil {
			return nil, err
		}
		type hit struct {
			fit    [3]int
			result SwissmilkResult
		}
		var hits []hit
		for position, link := range urls {
			draft := drafts[position]
			if draft == nil {
				continue
			}
			ingredients := make([]useup.Ingredient, len(draft.Ingredients))
			for i, ing := range draft.Ingredients {
				ingredients[i] = useup.Ingredient{Name: ing.Name, Note: ing.Note}
			}
			used, missing := useup.Check(ingredients, typed, set.Staples)
			if len(used) == 0 || in.Mode == "cook_now" && len(missing) > useup.MaxMissing {
				continue
			}
			result := SwissmilkResult{Title: draft.Title, URL: link, Used: used, Missing: missing}
			if draft.ImageURL != nil && *draft.ImageURL != "" {
				photo := "/api/use-up/swissmilk/photo/" + s.Swissmilk.RememberPhoto(*draft.ImageURL)
				result.Photo = &photo
			}
			if number, ok := swissmilk.RecipeID(link); ok {
				id, mine := have[number]
				if mine {
					result.RecipeID = &id
				}
				result.Waiting = waiting[number] && !mine
			}
			a, b := useup.Fit(in.Mode, used, missing)
			hits = append(hits, hit{[3]int{a, b, position}, result})
		}
		sort.SliceStable(hits, func(i, j int) bool {
			x, y := hits[i].fit, hits[j].fit
			return x[0] < y[0] || x[0] == y[0] && (x[1] < y[1] || x[1] == y[1] && x[2] < y[2])
		})
		out := make([]SwissmilkResult, len(hits))
		for i, h := range hits {
			out[i] = h.result
		}
		return &struct{ Body []SwissmilkResult }{out}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "swissmilk_photo", Method: http.MethodGet, Path: "/api/use-up/swissmilk/photo/{key}", Tags: tags,
		Summary:     "Photo",
		Description: "Only photos a search handed out, so this is never a way to fetch anything else.",
	}, func(ctx context.Context, in *struct {
		Key string `path:"key"`
	}) (*huma.StreamResponse, error) {
		ctx, cancel := context.WithTimeout(ctx, photoBudget)
		data, err := s.Swissmilk.Thumb(ctx, in.Key)
		cancel()
		if err != nil {
			return nil, apierr.NotFound("not_found")
		}
		return &huma.StreamResponse{Body: func(ctx huma.Context) {
			ctx.SetHeader("Content-Type", "image/jpeg")
			ctx.SetHeader("Cache-Control", "private, max-age=86400")
			_, _ = ctx.BodyWriter().Write(data)
		}}, nil
	})
}

// searchLinks asks Swissmilk for the recipe links, and gives up when ctx ends even if the fetch hasn't noticed yet.
func (s *server) searchLinks(ctx context.Context, words []string) ([]string, error) {
	type answer struct {
		urls []string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		urls, err := s.Swissmilk.SearchLinks(ctx, words)
		got <- answer{urls, err}
	}()
	select {
	case a := <-got:
		return a.urls, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readRecipes reads the recipe pages, searchParallel at a time, until ctx ends: the draft of each link, nil for a page
// that can't be loaded or read, or that wasn't there in time (such a page is left out, never an error for the whole
// search).
func (s *server) readRecipes(ctx context.Context, urls []string) []*recipes.Draft {
	var mu sync.Mutex
	drafts := make([]*recipes.Draft, len(urls))
	slots := make(chan struct{}, searchParallel)
	var wg sync.WaitGroup
	for i, link := range urls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			draft, ok, err := s.Swissmilk.Recipe(ctx, link)
			if err != nil || !ok {
				return
			}
			mu.Lock()
			drafts[i] = &draft
			mu.Unlock()
		}()
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-ctx.Done():
	}
	mu.Lock()
	defer mu.Unlock()
	return append([]*recipes.Draft(nil), drafts...)
}

func openCutoff(now time.Time) stored.NullTime {
	return stored.NullTime{V: inbox.OpenCutoff(now), Valid: true}
}
