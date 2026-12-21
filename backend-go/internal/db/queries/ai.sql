-- name: InsertAiCall :one
-- ai.take_call: one counted call of the AI service.
INSERT INTO ai_calls (user_id, at, purpose, item_id, recipe_id) VALUES (?, ?, ?, ?, ?) RETURNING id;

-- name: AiCallTimesSince :many
-- ai.calls_last_hour: when the person's calls since `since` (exclusive) were made, oldest first.
SELECT at FROM ai_calls WHERE user_id = ? AND at > ? ORDER BY at, id;

-- name: SetAiCallTokens :exec
UPDATE ai_calls SET tokens = ? WHERE id = ?;

-- name: AiCallsPerUserSince :many
-- ai_usage: the calls since the month began, per person (a call of a removed person has no name: not listed).
SELECT u.name AS user_name, count(a.id) AS calls
FROM ai_calls a JOIN users u ON u.id = a.user_id
WHERE a.at >= ?
GROUP BY u.name
ORDER BY u.name;

-- name: CountAiCalls :one
SELECT count(*) FROM ai_calls;
