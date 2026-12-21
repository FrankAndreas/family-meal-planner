package api

// "Was habe ich?": recipes from the family's own collection for what's at home, and the ingredient names to type them
// (use_up_api.py).

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/apierr"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/settings"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/useup"
)

// maxNames is how many ingredient names are suggested.
const maxNames = 10

// UseUpOut is schemas.UseUpOut: a recipe for what's at home, which typed ingredients it uses, and what's missing
// (neither typed nor a basic).
type UseUpOut struct {
	recipes.Summary
	Used    []string `json:"used"`
	Missing []string `json:"missing"`
}

// haveQuery is the query of the searches: what is at home, and what to look for. At most 20 words (checked by tooMany: a
// query's list length isn't checked by Huma).
type haveQuery struct {
	Have []string `query:"have,explode"`
	Mode string   `query:"mode" enum:"use_up,cook_now" default:"use_up"`
}

func (s *server) registerUseUp() {
	tags := []string{"use-up"}

	loggedIn(s, huma.Operation{
		OperationID: "use_up", Method: http.MethodGet, Path: "/api/use-up", Tags: tags, Summary: "Use Up",
	}, func(ctx context.Context, in *haveQuery) (*struct{ Body []UseUpOut }, error) {
		if err := in.tooMany(); err != nil {
			return nil, err
		}
		typed := useup.TypedWords(in.Have)
		if len(typed) == 0 {
			return &struct{ Body []UseUpOut }{}, nil
		}
		tx := q.New(s.DB)
		set, err := settings.Get(ctx, tx)
		if err != nil {
			return nil, err
		}
		live, err := recipes.LiveRecipes(ctx, tx)
		if err != nil {
			return nil, err
		}
		type hit struct {
			recipe        recipes.Live
			used, missing []string
		}
		var hits []hit
		for _, r := range live {
			ingredients := make([]useup.Ingredient, len(r.Ingredients))
			for i, ing := range r.Ingredients {
				ingredients[i] = useup.Ingredient{Name: ing.Name, Note: ing.Note}
			}
			used, missing := useup.Check(ingredients, typed, set.Staples)
			if len(used) == 0 || in.Mode == "cook_now" && len(missing) > useup.MaxMissing {
				continue
			}
			hits = append(hits, hit{r, used, missing})
		}
		ids := make([]int64, len(hits))
		for i, h := range hits {
			ids[i] = h.recipe.ID
		}
		votes, err := recipes.LoadVotes(ctx, tx, ids, dayText(s.day()))
		if err != nil {
			return nil, err
		}
		me := auth.FromContext(ctx).ID
		out := make([]UseUpOut, len(hits))
		titles := make([]string, len(hits))
		fits := make([][2]int, len(hits))
		order := make([]int, len(hits))
		for i, h := range hits {
			// Never eaten counts as longest ago: the empty text is before every date
			out[i] = UseUpOut{Summary: votes.Summary(h.recipe.Recipe, me), Used: h.used, Missing: h.missing}
			titles[i] = pytext.SortKey(h.recipe.Title)
			fits[i][0], fits[i][1] = useup.Fit(in.Mode, h.used, h.missing)
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool {
			i, j := order[a], order[b]
			if fits[i] != fits[j] {
				return fits[i][0] < fits[j][0] || fits[i][0] == fits[j][0] && fits[i][1] < fits[j][1]
			}
			if x, y := lastEaten(out[i].Summary), lastEaten(out[j].Summary); x != y {
				return x < y
			}
			return titles[i] < titles[j]
		})
		sorted := make([]UseUpOut, len(out))
		for n, i := range order {
			sorted[n] = out[i]
		}
		return &struct{ Body []UseUpOut }{sorted}, nil
	})

	loggedIn(s, huma.Operation{
		OperationID: "ingredient_names", Method: http.MethodGet, Path: "/api/ingredient-names", Tags: tags,
		Summary:     "Ingredient Names",
		Description: "Ingredient names of the collection containing `q`, those starting with it first: so people type the words the recipes use.",
	}, func(ctx context.Context, in *struct {
		Q string `query:"q"`
	}) (*struct{ Body []string }, error) {
		needle := pytext.SortKey(pytext.Strip(in.Q))
		if needle == "" {
			return &struct{ Body []string }{}, nil
		}
		live, err := recipes.LiveRecipes(ctx, q.New(s.DB))
		if err != nil {
			return nil, err
		}
		names := map[string]string{}
		for _, r := range live {
			for _, ing := range r.Ingredients {
				name := pytext.Strip(ing.Name)
				key := pytext.SortKey(name)
				if _, seen := names[key]; strings.Contains(key, needle) && !seen {
					names[key] = name
				}
			}
		}
		keys := make([]string, 0, len(names))
		for k := range names {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := strings.HasPrefix(keys[i], needle), strings.HasPrefix(keys[j], needle)
			if a != b {
				return a
			}
			return keys[i] < keys[j]
		})
		if len(keys) > maxNames {
			keys = keys[:maxNames]
		}
		out := make([]string, len(keys))
		for i, k := range keys {
			out[i] = names[k]
		}
		return &struct{ Body []string }{out}, nil
	})
}

// lastEaten is when the recipe was last eaten: "" for never, which sorts before every date.
func lastEaten(s recipes.Summary) string {
	if s.LastEaten == nil {
		return ""
	}
	return *s.LastEaten
}

// maxHave is how many words may be typed.
const maxHave = 20

// tooMany is the 422 for more than maxHave words, as FastAPI's Query(max_length=20) answers it.
func (q haveQuery) tooMany() error {
	if len(q.Have) <= maxHave {
		return nil
	}
	return &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem{{
		Type: "too_long", Loc: []any{"query", "have"}, Msg: "List should have at most 20 items after validation, not " + strconv.Itoa(len(q.Have)),
	}}}
}
