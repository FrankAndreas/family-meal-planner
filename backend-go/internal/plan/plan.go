// Package plan is the week plan's entries, for every part of the app (the plan, the shopping list) (plan.py), and the
// rules of the plan's week: closing, and which slots are counted (plan_api.py).
package plan

import (
	"context"
	"sort"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/weeks"
)

// Slots are the meals of a day, in order.
var Slots = []string{"breakfast", "snack", "lunch", "dinner"}

// UsualSlots are the slots counted without a history: Zmittag and Znacht.
var UsualSlots = []string{"lunch", "dinner"}

// SlotIndex is the place of a slot in the day (Python's SLOTS.index).
func SlotIndex(slot string) int {
	for i, s := range Slots {
		if s == slot {
			return i
		}
	}
	return len(Slots)
}

func date(day time.Time) stored.Date { return stored.Date{Time: weeks.Day(day)} }

// Between is entries_between: the entries from `first` to `last`, both included, in plan order.
func Between(ctx context.Context, tx *q.Queries, first, last time.Time) ([]q.PlanEntry, error) {
	entries, err := tx.PlanEntriesBetween(ctx, q.PlanEntriesBetweenParams{Date: date(first), Date_2: date(last)})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if !a.Date.Equal(b.Date.Time) {
			return a.Date.Before(b.Date.Time)
		}
		if x, y := SlotIndex(a.Slot), SlotIndex(b.Slot); x != y {
			return x < y
		}
		if a.Position != b.Position {
			return a.Position < b.Position
		}
		return a.ID < b.ID
	})
	return entries, nil
}

// Week is entries_in_week: the entries of the week starting on `start`, in plan order.
func Week(ctx context.Context, tx *q.Queries, start time.Time) ([]q.PlanEntry, error) {
	return Between(ctx, tx, start, start.AddDate(0, 0, 6))
}

// Recipes are the recipes of entries (also deleted ones), by id.
func Recipes(ctx context.Context, tx *q.Queries, entries []q.PlanEntry) (map[int64]q.Recipe, error) {
	found := map[int64]q.Recipe{}
	for _, e := range entries {
		if !e.RecipeID.Valid {
			continue
		}
		if _, ok := found[e.RecipeID.Int64]; ok {
			continue
		}
		r, err := tx.RecipeByID(ctx, e.RecipeID.Int64)
		if err != nil {
			return nil, err
		}
		found[r.ID] = r
	}
	return found, nil
}

// Closed is _closed: all days inside stored closures. After a change of the first day, a week only partly closed shows
// open.
func Closed(ctx context.Context, tx *q.Queries, first, last time.Time) (bool, error) {
	closures, err := tx.ClosuresOverlapping(ctx, q.ClosuresOverlappingParams{Start: date(last), End: date(first)})
	if err != nil {
		return false, err
	}
	covered := map[time.Time]bool{}
	for _, c := range closures {
		for d := weeks.Day(c.Start.Time); !d.After(c.End.Time); d = d.AddDate(0, 0, 1) {
			covered[d] = true
		}
	}
	for _, d := range weeks.Days(first) {
		if !covered[d] {
			return false, nil
		}
	}
	return true, nil
}

// NeedsClosing is _needs_closing: the week before `start` is over, not closed, and had recipes planned.
func NeedsClosing(ctx context.Context, tx *q.Queries, start, today time.Time) (bool, error) {
	first, last := start.AddDate(0, 0, -7), start.AddDate(0, 0, -1)
	// A week can be closed on its last day: Friday's planning session starts by closing the week ending today
	if last.After(today) {
		return false, nil
	}
	closed, err := Closed(ctx, tx, first, last)
	if err != nil || closed {
		return false, err
	}
	return tx.HasPlannedRecipe(ctx, q.HasPlannedRecipeParams{Date: date(first), Date_2: date(last)})
}

// CountedSlots is counted_slots: the slots the counter counts: those planned on at least half the days of the four weeks
// before. Counting every Zmorge and Znüni makes a well-planned week look half empty (UX review). Without such a
// history, Zmittag and Znacht. A week planned far ahead looks back from today, not from its own empty weeks before.
func CountedSlots(ctx context.Context, tx *q.Queries, start, today time.Time) ([]string, error) {
	end := start
	if tomorrow := today.AddDate(0, 0, 1); tomorrow.Before(end) {
		end = tomorrow
	}
	rows, err := tx.DaysPerSlot(ctx, q.DaysPerSlotParams{Date: date(end.AddDate(0, 0, -28)), Date_2: date(end)})
	if err != nil {
		return nil, err
	}
	regular := map[string]bool{}
	for _, r := range rows {
		if r.Days >= 14 {
			regular[r.Slot] = true
		}
	}
	var counted []string
	for _, slot := range Slots {
		if regular[slot] {
			counted = append(counted, slot)
		}
	}
	if len(counted) == 0 {
		return UsualSlots, nil
	}
	return counted, nil
}

// NextPosition is _next_position: the place after the last entry of a slot of a day, without the entry exceptID (0 for none).
func NextPosition(ctx context.Context, tx *q.Queries, day time.Time, slot string, exceptID int64) (int64, error) {
	highest, err := tx.HighestPosition(ctx, q.HighestPositionParams{Date: date(day), Slot: slot, ID: exceptID})
	return highest + 1, err
}
