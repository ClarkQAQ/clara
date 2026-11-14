-- name: AgentWorkingContext :one
SELECT * FROM agent_contexts WHERE owner_id = ?;

-- name: AgentRunForStart :one
SELECT r.state, r.checkpoint, c.paused, CAST(EXISTS (
  SELECT 1 FROM runs pending WHERE pending.conversation_id = c.id
    AND pending.state = 'interrupted' AND pending.acknowledged = 0
) AS INTEGER) AS blocked, CAST(coalesce(retired.reason, '') AS TEXT) AS retired_mode
FROM runs r JOIN conversations c ON c.id = r.conversation_id
LEFT JOIN resident_retired_runs retired ON retired.run_id = r.id
WHERE r.id = ?;

-- name: StartAgentRun :exec
UPDATE runs SET state = 'running' WHERE id = ?;

-- name: UpdateTurnCheckpoint :execrows
UPDATE turns SET checkpoint = ? WHERE id = ? AND state = 'running';

-- name: UpdateResidentRunCheckpoint :execrows
UPDATE resident_runs SET checkpoint = ? WHERE id = ? AND state = 'running';

-- name: UpdateAgentWorkingContext :execrows
UPDATE agent_contexts
SET history = sqlc.arg(history), prompt_window = sqlc.narg(prompt_window), version = version + 1
WHERE owner_id = (SELECT conversation_id FROM runs WHERE id = sqlc.arg(run_id))
  AND version = sqlc.arg(expected_version);

-- name: ReplaceAgentHistory :execrows
UPDATE agent_contexts SET history = ?, prompt_window = NULL, version = version + 1
WHERE owner_id = ? AND version = sqlc.arg(expected_version);

-- name: ResetAgentWorkingContext :exec
UPDATE agent_contexts SET history = '[]', prompt_window = NULL, version = version + 1
WHERE owner_id = ?;

-- name: ResetAgentContextFloor :exec
UPDATE conversations SET seed = NULL, context_floor = max(context_floor, coalesce((
  SELECT max(r.rowid) FROM runs r WHERE r.conversation_id = sqlc.arg(owner_id)
), 0)) WHERE id = sqlc.arg(owner_id);

-- name: ProjectContextMessages :many
SELECT id, role, channel_id, created_at, body, attachments, question_quote FROM (
  SELECT m.sequence, m.id, m.role, m.channel_id, m.created_at, m.attachments, m.question_quote,
    CAST(CASE WHEN CAST(sqlc.arg(project_workspace) AS INTEGER) <> 0 AND p.skills <> '[]' THEN p.draft ELSE m.body END AS TEXT) AS body
  FROM messages m LEFT JOIN submissions p ON p.id = m.id
  WHERE m.conversation_id = sqlc.arg(conversation_id) AND m.role IN ('user', 'assistant', 'clara', 'channel')
    AND (p.id IS NULL OR p.status = 'delivered')
  ORDER BY m.sequence DESC LIMIT 200
) ORDER BY sequence;

-- name: ClearProjectTurnCheckpoints :exec
UPDATE turns SET checkpoint = NULL WHERE conversation_id = ? AND checkpoint IS NOT NULL;

-- name: ClearProjectGoalSummary :exec
UPDATE goals SET summary = '' WHERE conversation_id = ?;
