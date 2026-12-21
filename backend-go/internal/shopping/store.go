package shopping

import (
	"context"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
)

// Tick is _tick: ticks or unticks a meal; the other parent doing the same at the same moment is no conflict.
func Tick(ctx context.Context, tx *q.Queries, listID, entryID int64, ticked bool) error {
	if ticked {
		return tx.TickShoppingMeal(ctx, q.TickShoppingMealParams{ListID: listID, EntryID: entryID})
	}
	return tx.DeleteShoppingMeal(ctx, q.DeleteShoppingMealParams{ListID: listID, EntryID: entryID})
}

// Choose is _choose: sets a line's choice; the same choice made by the other parent at the same moment is no conflict.
func Choose(ctx context.Context, tx *q.Queries, listID int64, key string, buy bool) error {
	return tx.ChooseShoppingLine(ctx, q.ChooseShoppingLineParams{ListID: listID, Key: key, Buy: buy})
}
