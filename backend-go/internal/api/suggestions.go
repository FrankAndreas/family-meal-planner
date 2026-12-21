package api

// What to cook next week: the suggestion panel's tabs on the planning screen (suggestions_api.py).

import (
	"context"
	"database/sql"
	"net/http"
	"sort"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/auth"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/categories"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
)

// minAverageLongAgo: "Lange her" leaves out what the family didn't like.
const minAverageLongAgo = 3

// skippedNotReplanned is _skipped_not_replanned: recipes marked not eaten (in the past) and not planned on any later
// day: when they were skipped (YYYY-MM-DD).
func (s *server) skippedNotReplanned(ctx context.Context, tx *q.Queries) (map[int64]string, error) {
	rows, err := tx.SkippedRecipes(ctx, storedDay(s.day()))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return map[int64]string{}, nil
	}
	ids := make([]sql.NullInt64, 0, len(rows))
	skipped := make(map[int64]string, len(rows))
	for _, r := range rows {
		skipped[r.RecipeID.Int64] = r.Skipped
		ids = append(ids, r.RecipeID)
	}
	latest, err := tx.LatestPlannedDays(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[int64]string{}
	for _, l := range latest {
		if day := skipped[l.RecipeID.Int64]; l.Latest <= day {
			out[l.RecipeID.Int64] = day
		}
	}
	return out, nil
}

func (s *server) registerSuggestions() {
	loggedIn(s, huma.Operation{
		OperationID: "suggestions", Method: http.MethodGet, Path: "/api/suggestions", Tags: []string{"suggestions"},
		Summary: "Suggestions",
	}, func(ctx context.Context, in *struct {
		Tab string `query:"tab" enum:"favorites,long_ago,new,again" required:"true"`
		Q   string `query:"q"`
		Tag string `query:"tag"`
		// The slot being planned: what fits it comes first, nothing is left out
		Slot  string `query:"slot" enum:"breakfast,snack,lunch,dinner"`
		Limit int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
	}) (*struct{ Body []recipes.Summary }, error) {
		tx := q.New(s.DB)
		live, err := recipes.LiveRecipes(ctx, tx)
		if err != nil {
			return nil, err
		}
		live = recipes.Filter(live, in.Q, in.Tag, "")
		ids := make([]int64, len(live))
		for i, r := range live {
			ids[i] = r.ID
		}
		votes, err := recipes.LoadVotes(ctx, tx, ids, dayText(s.day()))
		if err != nil {
			return nil, err
		}
		me := auth.FromContext(ctx).ID
		summaries := make(map[int64]recipes.Summary, len(live))
		for _, r := range live {
			summaries[r.ID] = votes.Summary(r.Recipe, me)
		}
		byTitle := append([]recipes.Live(nil), live...)
		recipes.SortByTitle(byTitle)

		var chosen []recipes.Live
		switch in.Tab {
		case "favorites":
			for _, r := range byTitle {
				if summaries[r.ID].FavoriteCount > 0 {
					chosen = append(chosen, r)
				}
			}
			// Best average first; unrated ones after all rated ones
			avg := func(r recipes.Live) float64 {
				if a := summaries[r.ID].RatingAvg; a != nil {
					return *a
				}
				return 0
			}
			sort.SliceStable(chosen, func(i, j int) bool { return avg(chosen[i]) > avg(chosen[j]) })
		case "long_ago":
			for _, r := range byTitle {
				sum := summaries[r.ID]
				if sum.TimesEaten > 0 && (sum.RatingAvg == nil || *sum.RatingAvg >= minAverageLongAgo) {
					chosen = append(chosen, r)
				}
			}
			sort.SliceStable(chosen, func(i, j int) bool { return lastEaten(summaries[chosen[i].ID]) < lastEaten(summaries[chosen[j].ID]) })
		case "new":
			for _, r := range live {
				if summaries[r.ID].TimesEaten == 0 {
					chosen = append(chosen, r)
				}
			}
			sort.SliceStable(chosen, func(i, j int) bool {
				a, b := chosen[i], chosen[j]
				if !a.CreatedAt.Equal(b.CreatedAt.Time) {
					return a.CreatedAt.After(b.CreatedAt.Time)
				}
				return a.ID > b.ID
			})
		default:
			skipped, err := s.skippedNotReplanned(ctx, tx)
			if err != nil {
				return nil, err
			}
			for _, r := range byTitle {
				if _, ok := skipped[r.ID]; ok {
					chosen = append(chosen, r)
				}
			}
			sort.SliceStable(chosen, func(i, j int) bool { return skipped[chosen[i].ID] > skipped[chosen[j].ID] })
		}
		if in.Slot != "" {
			// A stable sort: inside each group the tab's own order stays
			group := make(map[int64]int, len(chosen))
			for _, r := range chosen {
				group[r.ID] = categories.SlotGroup(categories.Clean(r.Categories.V), in.Slot)
			}
			sort.SliceStable(chosen, func(i, j int) bool { return group[chosen[i].ID] < group[chosen[j].ID] })
		}
		if len(chosen) > in.Limit {
			chosen = chosen[:in.Limit]
		}
		out := make([]recipes.Summary, len(chosen))
		for i, r := range chosen {
			out[i] = summaries[r.ID]
		}
		return &struct{ Body []recipes.Summary }{out}, nil
	})
}
