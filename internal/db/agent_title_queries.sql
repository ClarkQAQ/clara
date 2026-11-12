-- name: InsertAgentConversationTitleJob :exec
INSERT INTO conversation_title_jobs(conversation_id,private) VALUES(?,?);

-- name: SetAgentConversationTitleFallback :execrows
UPDATE conversation_title_jobs SET fallback_set=1 WHERE conversation_id=? AND fallback_set=0;

-- name: AgentConversationTitleInput :one
SELECT m.id FROM conversation_title_jobs j JOIN messages m ON m.conversation_id=j.conversation_id
JOIN turn_inputs i ON i.message_id=m.id
WHERE j.conversation_id=sqlc.arg(conversation_id) AND j.turn_id IS NULL
  AND i.turn_id=sqlc.arg(turn_id) AND i.delivered=1 AND m.role IN ('user','channel')
ORDER BY m.sequence LIMIT 1;

-- name: SetAgentConversationTitleReply :exec
UPDATE conversation_title_jobs SET turn_id=CAST(sqlc.arg(turn_id) AS TEXT),message_id=CAST(sqlc.arg(message_id) AS TEXT)
WHERE conversation_id=sqlc.arg(conversation_id) AND turn_id IS NULL;

-- name: AgentConversationTitleJob :one
SELECT c.id AS conversation_id,c.account_id,t.id AS turn_id,t.model_alias,t.reasoning_effort,
  CAST(coalesce(p.draft,m.body) AS TEXT) AS user_body,m.body AS submitted_body,m.attachments,a.body AS assistant_reply,j.private
FROM conversation_title_jobs j
JOIN conversations c ON c.id=j.conversation_id
JOIN turns t ON t.id=j.turn_id
JOIN messages m ON m.id=j.message_id
JOIN messages a ON a.id=t.id || ':answer' AND a.conversation_id=c.id
LEFT JOIN submissions p ON p.id=m.id
WHERE j.turn_id IS NOT NULL AND c.locked=0
ORDER BY a.sequence LIMIT 1;

-- name: AgentConversationTitleJobReady :one
SELECT c.id FROM conversation_title_jobs j JOIN conversations c ON c.id=j.conversation_id
WHERE j.conversation_id=sqlc.arg(conversation_id) AND j.turn_id=CAST(sqlc.arg(turn_id) AS TEXT) AND c.locked=0;

-- name: AgentConversationTitlePending :one
SELECT CAST(EXISTS (
  SELECT 1 FROM conversation_title_jobs j WHERE j.conversation_id=? AND j.turn_id IS NOT NULL
) AS INTEGER) AS title_pending;

-- name: RemoveAgentConversationTitleJob :execrows
DELETE FROM conversation_title_jobs
WHERE conversation_id=sqlc.arg(conversation_id) AND turn_id=CAST(sqlc.arg(turn_id) AS TEXT)
  AND EXISTS (SELECT 1 FROM conversations c WHERE c.id=conversation_title_jobs.conversation_id AND c.locked=0);

-- name: CancelAgentConversationTitleJob :one
DELETE FROM conversation_title_jobs WHERE conversation_id=?
RETURNING CAST(turn_id IS NOT NULL AS INTEGER) AS title_pending;
