-- name: ListConversationActivity :many
SELECT c.id, c.title, c.locked, c.read_sequence,
  CAST(c.locked=0 AND EXISTS (
    SELECT 1 FROM conversation_title_jobs j WHERE j.conversation_id=c.id AND j.turn_id IS NOT NULL
  ) AS INTEGER) AS title_pending,
  CAST(coalesce(
    (SELECT CASE WHEN t.state='running' AND EXISTS (
      SELECT 1 FROM question_waits w WHERE w.turn_id=t.id AND w.deadline_ms=0 AND w.resolved_at=0
    ) THEN 'waiting_for_input' ELSE t.state END
    FROM turns t WHERE t.conversation_id=c.id AND t.state IN ('queued','running')),
    (SELECT t.state FROM resident_runs t WHERE t.conversation_id=c.id AND t.state IN ('queued','running')),
    ''
  ) AS TEXT) AS state,
  CAST(coalesce(m.sequence, 0) AS INTEGER) AS latest_reply_sequence,
  CAST(CASE WHEN c.locked=0 AND m.sequence>c.read_sequence THEN substr(trim(m.body), 1, 160) ELSE '' END AS TEXT) AS preview
FROM conversations c
LEFT JOIN messages m ON c.archived=0 AND m.sequence=(
  SELECT r.sequence FROM sidebar_replies r WHERE r.conversation_id=c.id ORDER BY r.sequence DESC LIMIT 1
)
WHERE c.account_id=? AND c.temporary=0
ORDER BY c.id;

-- name: MarkConversationRead :one
UPDATE conversations
SET read_sequence=max(read_sequence, CAST(sqlc.arg(through_message_sequence) AS INTEGER))
WHERE account_id=sqlc.arg(account_id) AND id=sqlc.arg(conversation_id)
  AND EXISTS (
    SELECT 1 FROM sidebar_replies r
    WHERE r.conversation_id=conversations.id AND r.sequence=sqlc.arg(through_message_sequence)
  )
RETURNING read_sequence;

-- name: SetConversationLocked :exec
UPDATE conversations SET locked=? WHERE id=?;
