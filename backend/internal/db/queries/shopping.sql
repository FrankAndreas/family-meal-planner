-- name: OpenShoppingList :one
-- shopping_api._open: the open list (there is at most one), the lowest id.
SELECT * FROM shopping_lists ORDER BY id LIMIT 1;

-- name: InsertShoppingList :one
-- singleton is 1 and unique: two parents starting a list at the same moment still get one list.
INSERT INTO shopping_lists (week_start, singleton, created_by, created_at, updated_by, updated_at)
VALUES (?, 1, ?, ?, ?, ?)
RETURNING id;

-- name: DeleteShoppingList :exec
-- Its meals, choices and extras go with it (ON DELETE CASCADE).
DELETE FROM shopping_lists WHERE id = ?;

-- name: TouchShoppingList :exec
-- shopping_api._changed: who changed the list, and when.
UPDATE shopping_lists SET updated_by = ?, updated_at = ? WHERE id = ?;

-- name: ShoppingMealsOf :many
SELECT * FROM shopping_meals WHERE list_id = ? ORDER BY entry_id;

-- name: InsertShoppingMeal :exec
INSERT INTO shopping_meals (list_id, entry_id) VALUES (?, ?);

-- name: TickShoppingMeal :exec
-- shopping_api._tick: the other parent ticking the same meal at the same moment is no conflict.
INSERT INTO shopping_meals (list_id, entry_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: ShoppingChoicesOf :many
SELECT * FROM shopping_choices WHERE list_id = ?;

-- name: ChooseShoppingLine :exec
-- shopping_api._choose: the same choice made by the other parent at the same moment is no conflict.
INSERT INTO shopping_choices (list_id, "key", buy) VALUES (?, ?, ?)
ON CONFLICT (list_id, "key") DO UPDATE SET buy = excluded.buy;

-- name: DeleteShoppingChoice :exec
DELETE FROM shopping_choices WHERE list_id = ? AND "key" = ?;

-- name: ShoppingExtrasOf :many
-- By id too: two items added at the same moment can share a position, and the order must not flip between reads.
SELECT * FROM shopping_extras WHERE list_id = ? ORDER BY position, id;

-- name: NextExtraPosition :one
SELECT CAST(coalesce(max(position), -1) AS INTEGER) + 1 AS next_position FROM shopping_extras WHERE list_id = ?;

-- name: InsertShoppingExtra :exec
INSERT INTO shopping_extras (list_id, name, amount, position) VALUES (?, ?, ?, ?);

-- name: DeleteShoppingExtra :exec
DELETE FROM shopping_extras WHERE id = ? AND list_id = ?;

-- name: BringLogin :one
SELECT * FROM bring_login WHERE id = 1;

-- name: KeepBringLogin :exec
-- shopping_api.bring_login: a new login keeps Bring!'s session, never the password, and forgets the chosen list.
INSERT INTO bring_login (id, email, password, uuid, public_uuid, access_token, refresh_token, expires_at, list_uuid, list_name)
VALUES (1, ?, NULL, ?, ?, ?, ?, ?, NULL, NULL)
ON CONFLICT (id) DO UPDATE SET email = excluded.email, password = NULL, uuid = excluded.uuid,
    public_uuid = excluded.public_uuid, access_token = excluded.access_token, refresh_token = excluded.refresh_token,
    expires_at = excluded.expires_at, list_uuid = NULL, list_name = NULL;

-- name: RenewBringSession :exec
-- shopping_api._keep: the session as Bring! renewed it, the old password (from before sessions) gone.
UPDATE bring_login SET uuid = ?, public_uuid = ?, access_token = ?, refresh_token = ?, expires_at = ?, password = NULL
WHERE id = 1;

-- name: ChooseBringList :exec
UPDATE bring_login SET list_uuid = ?, list_name = ? WHERE id = 1;

-- name: DeleteBringLogin :exec
DELETE FROM bring_login WHERE id = 1;

-- name: ShoppingNames :many
-- The corrected names (added.sql).
SELECT * FROM shopping_names;

-- name: KeepShoppingName :exec
INSERT INTO shopping_names ("key", name) VALUES (?, ?) ON CONFLICT ("key") DO UPDATE SET name = excluded.name;

-- name: ForgetShoppingName :exec
DELETE FROM shopping_names WHERE "key" = ?;
