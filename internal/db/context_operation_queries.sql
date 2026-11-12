-- name: InsertContextOperation :exec
INSERT INTO context_operations(id,conversation_id,turn_id,action,state,after_message_sequence,started_at)
VALUES(sqlc.arg(id),sqlc.arg(conversation_id),sqlc.arg(turn_id),sqlc.arg(action),'running',
  coalesce((SELECT max(sequence) FROM messages WHERE conversation_id=sqlc.arg(conversation_id)),0),sqlc.arg(started_at));

-- name: ActiveContextOperation :one
SELECT CAST(EXISTS(SELECT 1 FROM context_operations WHERE conversation_id=? AND state='running') AS INTEGER);

-- name: ActiveManualContextOperation :one
SELECT id FROM context_operations WHERE conversation_id=? AND turn_id='' AND state='running';

-- name: UnfinishedManualContextOperations :many
SELECT id,conversation_id FROM context_operations WHERE turn_id='' AND state='running';

-- name: FinishContextOperation :execrows
UPDATE context_operations SET state=sqlc.arg(state),finished_at=sqlc.arg(finished_at)
WHERE id=sqlc.arg(id) AND conversation_id=sqlc.arg(conversation_id) AND state='running';

-- name: FinishRunContextOperations :execrows
UPDATE context_operations SET state=sqlc.arg(state),finished_at=sqlc.arg(finished_at)
WHERE conversation_id=sqlc.arg(conversation_id) AND turn_id=sqlc.arg(turn_id) AND state='running' AND id<>sqlc.arg(except_id);

-- name: TimelineContextOperations :many
SELECT * FROM context_operations
WHERE conversation_id=sqlc.arg(conversation_id) AND (
  (after_message_sequence>0 AND after_message_sequence BETWEEN CAST(sqlc.arg(first_message) AS INTEGER) AND CAST(sqlc.arg(last_message) AS INTEGER))
  OR (CAST(sqlc.arg(include_beginning) AS INTEGER)<>0 AND after_message_sequence=0)
  OR (CAST(sqlc.arg(include_active) AS INTEGER)<>0 AND state='running')
)
ORDER BY after_message_sequence,sequence;
