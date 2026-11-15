-- name: AgentFeedbackTarget :one
SELECT sequence, created_at, feedback, feedback_revision FROM messages
WHERE id = sqlc.arg(message_id) AND conversation_id = sqlc.arg(conversation_id) AND role = 'assistant';

-- name: InsertAgentFeedbackEvent :execlastid
INSERT INTO events(conversation_id, turn_id, kind, body, created_at)
VALUES(sqlc.arg(conversation_id), '', 'feedback', sqlc.arg(body), sqlc.arg(created_at));

-- name: UpdateAgentMessageFeedback :exec
UPDATE messages SET feedback = sqlc.arg(feedback), feedback_revision = sqlc.arg(feedback_revision), disliked = sqlc.arg(disliked)
WHERE id = sqlc.arg(message_id) AND conversation_id = sqlc.arg(conversation_id);

-- name: SaveMessageFeedback :one
INSERT INTO message_feedback(id, account_id, conversation_id, conversation_title, message_id, feedback, created_at, updated_at)
VALUES(sqlc.arg(id), sqlc.arg(account_id), sqlc.arg(conversation_id), sqlc.arg(conversation_title), sqlc.arg(message_id),
  sqlc.arg(feedback), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT(message_id) DO UPDATE SET feedback = excluded.feedback, updated_at = excluded.updated_at
RETURNING id;

-- name: WithdrawMessageFeedback :exec
UPDATE message_feedback SET feedback = 0, updated_at = sqlc.arg(updated_at) WHERE message_id = sqlc.arg(message_id);

-- name: CaptureMessageFeedbackSnapshot :exec
INSERT INTO message_feedback_snapshot_items(feedback_id, position, turn_id, created_at, kind, body)
SELECT CAST(sqlc.arg(feedback_id) AS INTEGER), row_number() OVER (ORDER BY message_sequence, sort_order, sequence), turn_id, created_at, kind, body
FROM (
  SELECT m.sequence AS sequence, m.turn_id AS turn_id, m.created_at AS created_at, 'message' AS kind,
    m.sequence AS message_sequence, 1 AS sort_order,
    json_object('id', m.id, 'role', m.role, 'text', CASE WHEN m.role = 'attachment' THEN '' ELSE m.body END,
      'reply_to', m.reply_to, 'question_quote', m.question_quote,
      'attachment_names', json(CASE WHEN m.role = 'attachment' THEN coalesce(
        (SELECT json_array(name) FROM (SELECT json_extract(
          CASE WHEN json_valid(m.body) THEN m.body ELSE '{}' END, '$.name') AS name) WHERE typeof(name) = 'text' AND name <> ''), '[]')
      ELSE (SELECT json_group_array(json_extract(file.value, '$.name'))
        FROM json_each(CASE WHEN json_valid(m.attachments) THEN m.attachments ELSE '[]' END) file
        WHERE CASE WHEN file.type = 'object' THEN json_type(file.value, '$.name') = 'text'
          AND json_extract(file.value, '$.name') <> '' ELSE 0 END) END)) AS body
  FROM messages m
  WHERE m.conversation_id = sqlc.arg(conversation_id) AND m.sequence <= sqlc.arg(target_sequence)
  AND NOT EXISTS (SELECT 1 FROM submissions s WHERE s.id = m.id AND s.status <> 'delivered')
  UNION ALL
  SELECT sequence, turn_id, created_at, 'tool', message_sequence, sort_order,
    json_object('name', coalesce(json_extract(call, '$.name'), fallback_name),
      'category', coalesce(json_extract(call, '$.category'), ''),
      'label', coalesce(json_extract(call, '$.label'), ''),
      'status', coalesce(json_extract(result, '$.status'), json_extract(call, '$.status'), ''),
      'input', coalesce(json_extract(call, '$.detail'), ''),
      'output', coalesce(json_extract(result, '$.detail'), ''),
      'input_truncated', json(CASE WHEN json_extract(call, '$.clipped') THEN 'true' ELSE 'false' END),
      'output_truncated', json(CASE WHEN json_extract(result, '$.clipped') THEN 'true' ELSE 'false' END))
  FROM (
    SELECT e.sequence, e.turn_id, e.created_at,
      coalesce(anchor.assistant_sequence, anchor.last_sequence) AS message_sequence,
      CASE WHEN anchor.assistant_sequence IS NOT NULL THEN 0 ELSE 2 END AS sort_order,
      CASE WHEN e.kind = 'tool.call' AND json_valid(e.body) THEN e.body ELSE '{}' END AS call,
      CASE WHEN e.kind = 'tool' THEN e.body ELSE '' END AS fallback_name,
      coalesce((SELECT r.body FROM events r WHERE r.turn_id = e.turn_id AND r.conversation_id = e.conversation_id
        AND r.kind = 'tool.result' AND r.created_at <= sqlc.arg(target_created_at)
        AND json_extract(CASE WHEN json_valid(r.body) THEN r.body ELSE '{}' END, '$.call') = e.sequence
        ORDER BY r.sequence DESC LIMIT 1), '{}') AS result
    FROM events e JOIN (
      SELECT m.turn_id, max(CASE WHEN m.role = 'assistant' THEN m.sequence END) AS assistant_sequence,
        max(m.sequence) AS last_sequence
      FROM messages m
      WHERE m.conversation_id = sqlc.arg(conversation_id) AND m.sequence <= sqlc.arg(target_sequence)
      AND m.turn_id <> '' AND NOT EXISTS (SELECT 1 FROM submissions s WHERE s.id = m.id AND s.status <> 'delivered')
      GROUP BY m.turn_id
    ) anchor ON anchor.turn_id = e.turn_id
    WHERE e.conversation_id = sqlc.arg(conversation_id) AND e.kind IN ('tool.call', 'tool')
    AND e.created_at <= sqlc.arg(target_created_at)
  )
) items;

-- name: ListMessageFeedback :many
SELECT * FROM message_feedback
WHERE (CAST(sqlc.arg(before_id) AS INTEGER) = 0 OR (updated_at, id) < (CAST(sqlc.arg(before_updated_at) AS INTEGER), CAST(sqlc.arg(before_id) AS INTEGER)))
  AND (CAST(sqlc.arg(account_id) AS TEXT) = '' OR account_id = sqlc.arg(account_id))
  AND (CAST(sqlc.arg(feedback) AS INTEGER) = -1 OR feedback = sqlc.arg(feedback))
  AND updated_at >= CAST(sqlc.arg(from) AS INTEGER)
  AND (CAST(sqlc.arg(until) AS INTEGER) = 0 OR updated_at < sqlc.arg(until))
ORDER BY updated_at DESC, id DESC LIMIT sqlc.arg(page_size);

-- name: GetMessageFeedback :one
SELECT * FROM message_feedback WHERE id = ?;

-- name: ListMessageFeedbackSnapshot :many
SELECT * FROM message_feedback_snapshot_items
WHERE feedback_id = sqlc.arg(feedback_id)
  AND (CAST(sqlc.arg(before_position) AS INTEGER) = 0 OR position < sqlc.arg(before_position))
ORDER BY position DESC LIMIT sqlc.arg(page_size);
