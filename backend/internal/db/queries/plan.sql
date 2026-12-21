-- name: PlanEntriesBetween :many
-- plan.entries_between: the entries from a day to a day, both included (the caller sorts them in plan order).
SELECT * FROM plan_entries WHERE date >= ? AND date <= ?;

-- name: PlanEntryByID :one
SELECT * FROM plan_entries WHERE id = ?;

-- name: InsertPlanEntry :one
INSERT INTO plan_entries (date, slot, position, recipe_id, note, people, eaten, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)
RETURNING id;

-- name: UpdatePlanEntry :exec
UPDATE plan_entries SET date = ?, slot = ?, position = ?, note = ?, people = ?, eaten = ? WHERE id = ?;

-- name: DeletePlanEntry :exec
DELETE FROM plan_entries WHERE id = ?;

-- name: HighestPosition :one
-- plan_api._next_position: the highest position in a slot of a day, without one entry (-1 for no entry at all).
SELECT CAST(coalesce(max(position), -1) AS INTEGER) AS highest FROM plan_entries WHERE date = ? AND slot = ? AND id != ?;

-- name: ShoppingLists :many
SELECT * FROM shopping_lists;

-- name: DeleteShoppingMeal :exec
DELETE FROM shopping_meals WHERE list_id = ? AND entry_id = ?;

-- name: ClosuresOverlapping :many
SELECT * FROM week_closures WHERE start <= ? AND "end" >= ?;

-- name: ClosureByStart :one
SELECT * FROM week_closures WHERE start = ?;

-- name: InsertClosure :exec
INSERT INTO week_closures (start, "end", closed_by, closed_at) VALUES (?, ?, ?, ?);

-- name: HasPlannedRecipe :one
-- plan_api._needs_closing: is a recipe planned in these days?
SELECT EXISTS (SELECT 1 FROM plan_entries WHERE date >= ? AND date <= ? AND recipe_id IS NOT NULL);

-- name: DaysPerSlot :many
-- plan_api.counted_slots: on how many different days each slot was planned in the weeks before.
SELECT slot, count(DISTINCT date) AS days FROM plan_entries WHERE date >= ? AND date < ? GROUP BY slot;

-- name: PlannedDatesBefore :many
-- plan_api.history: the days with entries before a day, the latest first.
SELECT DISTINCT date FROM plan_entries WHERE date < ? ORDER BY date DESC;

-- name: EatenDatesOfRecipe :many
-- plan_api.recipe_history: the days the recipe was eaten (stats.eaten_filter), the latest first.
SELECT date FROM plan_entries WHERE recipe_id = ? AND eaten = 1 AND date < ? ORDER BY date DESC;

-- name: PlannedPlacesOfRecipe :many
-- plan_api.recipe_planned: where the recipe is planned from a day on; twice in the same meal is still one place.
SELECT DISTINCT date, slot FROM plan_entries WHERE recipe_id = ? AND date >= ?;

-- name: SkippedRecipes :many
-- suggestions._skipped_not_replanned: recipes marked not eaten before a day, and the latest day of it.
SELECT recipe_id, CAST(max(date) AS TEXT) AS skipped FROM plan_entries
WHERE recipe_id IS NOT NULL AND eaten = 0 AND date < ? GROUP BY recipe_id;

-- name: LatestPlannedDays :many
-- The latest day each of these recipes is planned on, whatever its state.
SELECT recipe_id, CAST(max(date) AS TEXT) AS latest FROM plan_entries WHERE recipe_id IN (sqlc.slice('ids')) GROUP BY recipe_id;
