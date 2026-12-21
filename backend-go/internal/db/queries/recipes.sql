-- name: RecipeByID :one
SELECT * FROM recipes WHERE id = ?;

-- name: LiveRecipes :many
-- recipes.live_recipes: the recipes that are not deleted, in the order they were made.
SELECT * FROM recipes WHERE deleted_at IS NULL ORDER BY id;

-- name: IngredientsOfLiveRecipes :many
SELECT i.* FROM recipe_ingredients i JOIN recipes r ON r.id = i.recipe_id
WHERE r.deleted_at IS NULL ORDER BY i.recipe_id, i.position, i.id;

-- name: IngredientsOfRecipe :many
SELECT * FROM recipe_ingredients WHERE recipe_id = ? ORDER BY position, id;

-- name: InsertRecipe :one
INSERT INTO recipes (title, servings, servings_unit, prep_minutes, cook_minutes, steps, tags, categories, notes,
    source_kind, source_url, language, photo, created_by, created_at, updated_at, original)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateRecipe :exec
-- What a recipe form saves; updated_at changes only when something did (SQLAlchemy's onupdate).
UPDATE recipes
SET title = ?, servings = ?, servings_unit = ?, prep_minutes = ?, cook_minutes = ?, steps = ?, tags = ?,
    categories = ?, notes = ?, source_kind = ?, source_url = ?, language = ?, updated_at = ?
WHERE id = ?;

-- name: SetRecipePhoto :exec
UPDATE recipes SET photo = ?, updated_at = ? WHERE id = ?;

-- name: DeleteRecipeSoftly :exec
UPDATE recipes SET deleted_at = ?, updated_at = ? WHERE id = ?;

-- name: InsertIngredient :one
INSERT INTO recipe_ingredients (recipe_id, position, "group", amount, unit, name, note)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: DeleteIngredient :exec
DELETE FROM recipe_ingredients WHERE id = ?;

-- name: RatingsOfRecipes :many
-- Ratings.of many recipes, with who gave them, by the name's key.
SELECT r.recipe_id, r.user_id, r.stars, u.name, u.name_key
FROM ratings r JOIN users u ON u.id = r.user_id
WHERE r.recipe_id IN (sqlc.slice('ids'))
ORDER BY r.recipe_id, u.name_key, r.user_id;

-- name: FavoritesOfRecipes :many
SELECT recipe_id, user_id FROM favorites WHERE recipe_id IN (sqlc.slice('ids'));

-- name: EatenStats :many
-- stats.eaten_stats: when each recipe was last eaten and how often: before today, and not skipped.
SELECT recipe_id, CAST(max(date) AS TEXT) AS last_eaten, count(*) AS times
FROM plan_entries
WHERE date < CAST(sqlc.arg(today) AS TEXT) AND eaten = 1 AND recipe_id IN (sqlc.slice('ids'))
GROUP BY recipe_id;

-- name: GetRating :one
SELECT * FROM ratings WHERE recipe_id = ? AND user_id = ?;

-- name: InsertRating :exec
INSERT INTO ratings (recipe_id, user_id, stars, updated_at) VALUES (?, ?, ?, ?);

-- name: UpdateRating :exec
UPDATE ratings SET stars = ?, updated_at = ? WHERE recipe_id = ? AND user_id = ?;

-- name: DeleteRating :exec
DELETE FROM ratings WHERE recipe_id = ? AND user_id = ?;

-- name: GetFavorite :one
SELECT * FROM favorites WHERE recipe_id = ? AND user_id = ?;

-- name: InsertFavorite :exec
INSERT INTO favorites (recipe_id, user_id, created_at) VALUES (?, ?, ?);

-- name: DeleteFavorite :exec
DELETE FROM favorites WHERE recipe_id = ? AND user_id = ?;

-- name: InboxItemOfRecipe :one
-- The mail or pasted link a recipe was saved from (the first, if there are several), and who sent it.
SELECT i.id, i.kind, i.received_at, u.name AS user_name
FROM inbox_items i LEFT JOIN users u ON u.id = i.user_id
WHERE i.recipe_id = ? ORDER BY i.id LIMIT 1;

-- name: SetRecipeTranslation :exec
-- translate_recipe: the text in the family's language, the original kept, the tags in the family's spelling.
UPDATE recipes
SET title = ?, steps = ?, notes = ?, language = ?, tags = ?, original = ?, updated_at = ?
WHERE id = ?;

-- name: SetIngredientText :exec
UPDATE recipe_ingredients SET name = ?, note = ? WHERE id = ?;

-- name: SetRecipeTried :exec
-- categorize: the AI was asked about the recipe (it found no category).
UPDATE recipes SET ai_categorized_at = ?, updated_at = ? WHERE id = ?;

-- name: SetRecipeCategorized :exec
-- categorize: the AI was asked about the recipe and found categories.
UPDATE recipes SET categories = ?, ai_categorized_at = ?, updated_at = ? WHERE id = ?;
