// Package stats counts what was eaten (stats.py). An entry counts as eaten on a day before today, and not marked as
// skipped: tonight's dinner hasn't happened yet.
package stats

import (
	"context"
	"database/sql"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
)

// Eaten is eaten_stats: when each recipe was last eaten (YYYY-MM-DD, "" never) and how often, for all the ids.
func Eaten(ctx context.Context, tx *q.Queries, ids []int64, today string) (map[int64]recipes.Eaten, error) {
	out := make(map[int64]recipes.Eaten, len(ids))
	for _, id := range ids {
		out[id] = recipes.Eaten{}
	}
	if len(ids) == 0 {
		return out, nil
	}
	nullable := make([]sql.NullInt64, len(ids))
	for i, id := range ids {
		nullable[i] = sql.NullInt64{Int64: id, Valid: true}
	}
	rows, err := tx.EatenStats(ctx, q.EatenStatsParams{Today: today, Ids: nullable})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.RecipeID.Int64] = recipes.Eaten{Last: r.LastEaten, Times: r.Times}
	}
	return out, nil
}
