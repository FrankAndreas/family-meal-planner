package api

import "github.com/frankandreas/family-meal-planner/backend-go/internal/db/q"

// HideOpenList makes the start of a shopping list see none that is open, as a second parent starting one at the same moment
// would (test_two_parents_start_at_once); it undoes itself when the returned function is called.
func HideOpenList() (undo func()) {
	openHook = func(q.ShoppingList, bool) (q.ShoppingList, bool) { return q.ShoppingList{}, false }
	return func() { openHook = nil }
}

// IsSingletonConflict is isSingletonConflict.
func IsSingletonConflict(err error) bool { return isSingletonConflict(err) }
