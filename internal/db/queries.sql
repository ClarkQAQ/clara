-- name: AccountByID :one
SELECT * FROM accounts WHERE id = ?;

-- name: AccountByEmail :one
SELECT * FROM accounts WHERE email = ?;

-- name: AccountBySession :one
SELECT accounts.* FROM accounts JOIN sessions ON sessions.account_id = accounts.id
WHERE sessions.digest = ? AND sessions.expires_at > ? AND accounts.disabled=0;

-- name: Conversation :one
SELECT * FROM conversations WHERE account_id = ? AND id = ?;

-- name: ListConversations :many
SELECT * FROM conversations WHERE account_id = ? AND temporary=0 ORDER BY pinned DESC, updated_at DESC, id;

-- name: Timeline :many
SELECT * FROM (
  SELECT * FROM messages WHERE conversation_id = ? AND sequence > sqlc.arg(after)
  AND (sqlc.arg(before) = 0 OR sequence < sqlc.arg(before))
  ORDER BY sequence DESC LIMIT 500
) ORDER BY sequence;

-- name: ManagedTimeline :many
SELECT * FROM (
  SELECT * FROM messages WHERE conversation_id = ?
  AND (sqlc.arg(before) = 0 OR sequence < sqlc.arg(before))
  ORDER BY sequence DESC LIMIT 30
) ORDER BY sequence;

-- name: Events :many
SELECT * FROM events WHERE conversation_id = ? AND sequence > ? ORDER BY sequence LIMIT 128;

-- name: SearchMessages :many
SELECT messages.*, conversations.title FROM messages
JOIN conversations ON conversations.id = messages.conversation_id
WHERE messages.role IN ('user','assistant','clara','channel','attachment') AND conversations.account_id = ?
  AND conversations.temporary=0 AND instr(lower(messages.body), lower(sqlc.arg(term))) > 0
ORDER BY messages.sequence DESC LIMIT 50;

-- name: File :one
SELECT * FROM files WHERE account_id = ? AND path = ?;

-- name: Device :one
SELECT * FROM devices WHERE account_id = ? AND alias = ? AND enabled = 1;
