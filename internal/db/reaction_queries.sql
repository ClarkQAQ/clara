-- name: ClaraMessageReactionTarget :one
SELECT m.id FROM messages m JOIN resident_agents a ON a.id = m.conversation_id
WHERE a.account_id = sqlc.arg(account_id) AND a.id = sqlc.arg(conversation_id)
  AND m.id = sqlc.arg(message_id) AND m.channel_id = 'web' AND m.role IN ('user', 'assistant');

-- name: ClaraMessageReaction :one
SELECT * FROM clara_message_reactions WHERE message_id = ?;

-- name: UpsertClaraMessageReaction :exec
INSERT INTO clara_message_reactions(message_id, user_emoji, clara_emoji, version) VALUES(?, ?, ?, ?)
ON CONFLICT(message_id) DO UPDATE SET user_emoji = excluded.user_emoji, clara_emoji = excluded.clara_emoji, version = excluded.version;

-- name: InsertClaraMessageReactionEvent :execlastid
INSERT INTO events(conversation_id, turn_id, kind, body, created_at) VALUES(?, ?, 'message.reaction', ?, ?);

-- name: ClaraTimelineReactions :many
WITH selected(message_id) AS (
  SELECT message_id FROM clara_message_reactions
  WHERE message_id IN (SELECT value FROM json_each(CAST(sqlc.arg(message_ids) AS TEXT)))
  UNION
  SELECT r.message_id FROM clara_message_reactions r JOIN messages m ON m.id = r.message_id
  WHERE CAST(sqlc.arg(reactions_after) AS INTEGER) >= 0 AND r.version > sqlc.arg(reactions_after) AND m.conversation_id = sqlc.arg(conversation_id)
)
SELECT r.* FROM selected s JOIN clara_message_reactions r ON r.message_id = s.message_id ORDER BY r.version;

-- name: ClaraMessageReactionCall :one
SELECT * FROM clara_message_reaction_calls WHERE run_id = ? AND call_id = ?;

-- name: InsertClaraMessageReactionCall :exec
INSERT INTO clara_message_reaction_calls(run_id, call_id, message_id, emoji) VALUES(?, ?, ?, ?);
