-- name: InboxItemByID :one
SELECT * FROM inbox_items WHERE id = ?;

-- name: InboxItemWithUser :one
-- An item and the name of who sent it (inbox_api.item_out).
SELECT sqlc.embed(i), u.name AS user_name FROM inbox_items i LEFT JOIN users u ON u.id = i.user_id WHERE i.id = ?;

-- name: InboxItemIDByMessageID :one
SELECT id FROM inbox_items WHERE message_id = ? LIMIT 1;

-- name: UnfinishedInboxItems :many
-- inbox_api._unfinished for a parent: everything not yet a recipe, newest first.
SELECT sqlc.embed(i), u.name AS user_name FROM inbox_items i LEFT JOIN users u ON u.id = i.user_id
WHERE i.status != 'done' ORDER BY i.received_at DESC, i.id DESC;

-- name: UnfinishedInboxItemsOf :many
-- ... for a child: their own.
SELECT sqlc.embed(i), u.name AS user_name FROM inbox_items i LEFT JOIN users u ON u.id = i.user_id
WHERE i.status != 'done' AND i.user_id = ? ORDER BY i.received_at DESC, i.id DESC;

-- name: OpenURLItems :many
-- inbox.is_open: links still on their way to a recipe: waiting for a parent, being read (not stuck), or a draft to check.
SELECT * FROM inbox_items
WHERE kind = 'url' AND (status IN ('waiting', 'draft')
    OR (status = 'processing' AND (processing_since IS NULL OR processing_since >= ?)))
ORDER BY id;

-- name: InsertInboxItem :one
INSERT INTO inbox_items (kind, status, user_id, from_addr, subject, url, message_id, received_at, attachments, size,
    processing_since)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ReleaseInboxItem :exec
-- inbox.release: a parent's go.
UPDATE inbox_items SET status = 'processing', error = NULL, processing_since = ? WHERE id = ?;

-- name: FailInboxItem :exec
UPDATE inbox_items SET status = 'failed', error = ?, processing_since = NULL WHERE id = ?;

-- name: FinishInboxItem :exec
UPDATE inbox_items SET status = 'draft', error = NULL, draft = ?, ai_raw = ?, processing_since = NULL WHERE id = ?;

-- name: InboxItemDone :exec
-- inbox.saved_as: the draft became this recipe.
UPDATE inbox_items SET status = 'done', recipe_id = ? WHERE id = ?;

-- name: DeleteInboxItem :exec
DELETE FROM inbox_items WHERE id = ?;

-- name: ActiveUsersByEmail :many
-- The people a mail's sender may be: the address as the hub confirmed it, only those the hub still lists.
SELECT * FROM users WHERE email = ? AND is_active = 1 LIMIT 2;
