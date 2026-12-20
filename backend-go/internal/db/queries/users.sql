-- name: AllUsers :many
-- Every row, hidden ones too, in id order (hub_people._apply).
SELECT * FROM users ORDER BY id;

-- name: ActiveUserByHubID :one
SELECT * FROM users WHERE hub_id = ? AND is_active = 1 LIMIT 1;

-- name: UserByID :one
SELECT * FROM users WHERE id = ?;

-- name: ActiveUsers :many
SELECT * FROM users WHERE is_active = 1 ORDER BY name_key;

-- name: HiddenUsers :many
SELECT * FROM users WHERE is_active = 0 ORDER BY name_key;

-- name: SetUserName :exec
UPDATE users SET name = ?, name_key = ? WHERE id = ?;

-- name: UpdateUserFromHub :exec
-- What the hub gives a person the planner already has a row for: shown again (is_active), linked by hub_id.
UPDATE users
SET hub_id = ?, name = ?, name_key = ?, role = ?, language = ?, theme = ?, email = ?, is_active = 1
WHERE id = ?;

-- name: InsertUser :exec
INSERT INTO users (hub_id, name, name_key, role, language, theme, email, is_active, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?);

-- name: HideUser :exec
-- The hub no longer lists the person: hidden with their data, and their address isn't the hub's to share any more.
UPDATE users SET is_active = 0, email = NULL WHERE id = ?;

-- name: DeleteUser :exec
DELETE FROM users WHERE id = ?;
