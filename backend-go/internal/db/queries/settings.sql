-- name: SettingsRows :one
-- How many settings rows there are (the app has one, id 1).
SELECT count(*) FROM settings WHERE id = 1;

-- name: AddSettings :exec
-- The row a fresh database gets (settings_store.ensure_settings).
INSERT INTO settings (id, family_size, week_start, staples) VALUES (1, 4, 5, ?);
