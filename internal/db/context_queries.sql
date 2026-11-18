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

-- name: AddAgentContextUsage :exec
INSERT INTO agent_context_run_usage(conversation_id,run_id,calls,reported_calls,input_tokens,output_tokens,total_tokens,cache_read_tokens,cache_reported_calls)
VALUES(?,?,1,?,?,?,?,?,?)
ON CONFLICT(conversation_id,run_id) DO UPDATE SET
  calls=calls+excluded.calls, reported_calls=reported_calls+excluded.reported_calls,
  input_tokens=input_tokens+excluded.input_tokens, output_tokens=output_tokens+excluded.output_tokens,
  total_tokens=total_tokens+excluded.total_tokens, cache_read_tokens=cache_read_tokens+excluded.cache_read_tokens,
  cache_reported_calls=cache_reported_calls+excluded.cache_reported_calls;

-- name: LatestAgentContextUsage :one
SELECT r.id AS run_id,r.state,r.finished_at,
  CAST(coalesce(u.calls,0) AS INTEGER) AS calls,
  CAST(coalesce(u.reported_calls,0) AS INTEGER) AS reported_calls,
  CAST(coalesce(u.input_tokens,0) AS INTEGER) AS input_tokens,
  CAST(coalesce(u.output_tokens,0) AS INTEGER) AS output_tokens,
  CAST(coalesce(u.total_tokens,0) AS INTEGER) AS total_tokens,
  CAST(coalesce(u.cache_read_tokens,0) AS INTEGER) AS cache_read_tokens,
  CAST(coalesce(u.cache_reported_calls,0) AS INTEGER) AS cache_reported_calls
FROM (
  SELECT candidate.id,candidate.conversation_id,candidate.state,candidate.finished_at FROM runs candidate
  WHERE candidate.conversation_id=sqlc.arg(conversation_id) AND candidate.finished_at>0
    AND candidate.rowid>(SELECT context_floor FROM conversations WHERE id=sqlc.arg(conversation_id))
  ORDER BY candidate.finished_at DESC,candidate.rowid DESC LIMIT 1
) r LEFT JOIN agent_context_run_usage u ON u.conversation_id=r.conversation_id AND u.run_id=r.id;

-- name: AgentActiveContextRun :one
SELECT r.id, r.state, r.model_alias, r.reasoning_effort, CAST(coalesce(r.plan_mode, c.plan_mode) AS INTEGER) AS plan_mode
FROM runs r JOIN conversations c ON c.id = r.conversation_id
WHERE r.conversation_id = ? AND r.state IN ('running','queued')
ORDER BY (r.state = 'running') DESC, r.started_at DESC, r.id DESC LIMIT 1;
