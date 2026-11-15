-- name: ResidentPresentationState :one
SELECT x.version AS context_version, CAST(CASE
  WHEN a.paused = 1 THEN 'paused'
  WHEN EXISTS (SELECT 1 FROM resident_runs r WHERE r.conversation_id = a.id AND r.state = 'interrupted' AND r.acknowledged = 0) THEN 'blocked'
  WHEN EXISTS (SELECT 1 FROM resident_runs r WHERE r.conversation_id = a.id AND r.state = 'running') THEN 'running'
  WHEN EXISTS (SELECT 1 FROM resident_runs r WHERE r.conversation_id = a.id AND r.state = 'queued') THEN 'queued'
  ELSE 'idle' END AS TEXT) AS state
FROM resident_agents a JOIN agent_contexts x ON x.owner_id = a.id WHERE a.id = ?;

-- name: ResidentIDForAccount :one
SELECT id FROM resident_agents WHERE id = ? AND account_id = ?;

-- name: TimelineCallbackTargetDeleted :one
SELECT CAST(NOT EXISTS (SELECT 1 FROM conversations WHERE id = ? AND account_id = ?) AS INTEGER);

-- name: TimelineHasOlder :one
SELECT CAST(EXISTS (SELECT 1 FROM messages WHERE conversation_id = ? AND sequence < ?) AS INTEGER);

-- name: TimelineCursor :one
SELECT CAST(coalesce(max(sequence), 0) AS INTEGER) FROM events WHERE conversation_id = ?;

-- name: TimelineRevision :one
SELECT CAST(coalesce(max(sequence), 0) AS INTEGER) FROM events WHERE conversation_id = ? AND kind = 'timeline.regenerated';

-- name: TimelineLegacyFileGroupRows :many
WITH bounds AS (
  SELECT coalesce((
    SELECT p.sequence FROM messages p WHERE p.conversation_id = sqlc.arg(conversation_id)
      AND p.sequence < sqlc.arg(first_message) AND (p.turn_id <> '' OR p.role = 'assistant')
      AND p.role IN ('user', 'channel', 'clara', 'assistant', 'attachment')
    ORDER BY p.sequence DESC LIMIT 1 OFFSET 1
  ), 0) AS first_sequence, coalesce((
    SELECT n.sequence FROM messages n WHERE n.conversation_id = sqlc.arg(conversation_id)
      AND n.sequence > sqlc.arg(last_message) AND (n.turn_id <> '' OR n.role = 'assistant')
      AND n.role IN ('user', 'channel', 'clara', 'assistant', 'attachment')
    ORDER BY n.sequence LIMIT 1 OFFSET 1
  ), 9223372036854775807) AS last_sequence
)
SELECT m.id, m.sequence, m.turn_id, m.role,
  CAST(m.role = 'attachment' OR (m.role = 'assistant' AND m.attachments NOT IN ('', '[]', 'null')) AS INTEGER) AS has_files
FROM messages m CROSS JOIN bounds
WHERE m.conversation_id = sqlc.arg(conversation_id)
  AND m.role IN ('user', 'channel', 'clara', 'assistant', 'attachment')
  AND m.sequence BETWEEN bounds.first_sequence AND bounds.last_sequence
ORDER BY m.sequence;

-- name: TimelineFileMessages :many
SELECT * FROM messages
WHERE conversation_id = sqlc.arg(conversation_id)
  AND (role = 'attachment' OR (role = 'assistant' AND attachments NOT IN ('', '[]', 'null')))
  AND (turn_id IN (SELECT value FROM json_each(CAST(sqlc.arg(turn_ids) AS TEXT)))
    OR id IN (SELECT value FROM json_each(CAST(sqlc.arg(legacy_file_ids) AS TEXT))))
ORDER BY sequence;

-- name: TimelineRuns :many
SELECT t.id, t.state, t.error, CAST(t.state = 'interrupted' AND t.acknowledged = 0 AS INTEGER) AS requires_confirmation,
  CAST(coalesce(t.plan_mode + 1, 0) AS INTEGER) AS mode,
  CAST(coalesce((SELECT min(e.created_at) FROM events e WHERE e.turn_id = t.id AND e.kind = 'state' AND e.body = 'running'), 0) AS INTEGER) AS started_at,
  t.finished_at
FROM runs t WHERE t.conversation_id = sqlc.arg(conversation_id)
  AND (t.id IN (SELECT value FROM json_each(CAST(sqlc.arg(message_turns) AS TEXT)))
    OR (CAST(sqlc.arg(include_active) AS INTEGER) AND (t.state IN ('queued', 'running') OR (t.state = 'interrupted' AND t.acknowledged = 0))))
ORDER BY t.started_at DESC, t.rowid DESC;

-- name: TimelineProcessEvents :many
SELECT e.sequence, e.turn_id, e.kind, e.body FROM events e JOIN runs t ON t.id = e.turn_id
WHERE e.conversation_id = sqlc.arg(conversation_id) AND e.turn_id IN (SELECT value FROM json_each(CAST(sqlc.arg(turn_ids) AS TEXT)))
  AND (e.kind IN ('tool','tool.call','tool.result','resume','question','question.async','question.answered','question.canceled','step','step.text','progress','task','plan','channel.interrupted','channel.retry',
                  'model.start','model.end','reasoning.summary','reasoning.text')
    OR (e.kind = 'reasoning.preview' AND t.state = 'running')
    OR (e.kind = 'text.delta' AND t.state IN ('queued', 'running') AND e.sequence > coalesce(
      (SELECT max(sequence) FROM events WHERE turn_id = t.id AND (kind IN ('progress', 'resume', 'model.start') OR (kind = 'step' AND body <> 'final'))), 0)))
ORDER BY e.sequence;

-- name: TimelineStreamFloor :one
SELECT stream_floor FROM conversations WHERE id = ?;

-- name: DiagnosticActiveRuns :one
SELECT CAST(coalesce(sum(state = 'queued'), 0) AS INTEGER) AS queued,
  CAST(coalesce(sum(state = 'running'), 0) AS INTEGER) AS running
FROM runs WHERE state IN ('queued', 'running');

-- name: ReadSidebarVersion :one
SELECT version FROM sidebar_versions WHERE account_id = ?;

-- name: ListSidebarGroups :many
SELECT * FROM sidebar_groups WHERE account_id = ? ORDER BY position, id;

-- name: EnsureSidebarVersion :exec
INSERT INTO sidebar_versions(account_id) VALUES (?) ON CONFLICT DO NOTHING;

-- name: AdvanceSidebarVersion :execrows
UPDATE sidebar_versions SET version = version + 1 WHERE account_id = ? AND version = ?;

-- name: OwnedSidebarGroup :one
SELECT * FROM sidebar_groups WHERE id = ? AND account_id = ?;

-- name: InsertSidebarGroup :exec
INSERT INTO sidebar_groups(id, account_id, title, collapsed, icon, color, pinned, workspace_access, position)
VALUES (sqlc.arg(id), sqlc.arg(account_id), sqlc.arg(title), sqlc.arg(collapsed), sqlc.arg(icon), sqlc.arg(color),
  sqlc.arg(pinned), sqlc.arg(workspace_access),
  (SELECT coalesce(max(position), 0) + 1 FROM sidebar_groups WHERE account_id = sqlc.arg(account_id)));

-- name: UpdateSidebarGroup :exec
UPDATE sidebar_groups SET title = ?, collapsed = ?, icon = ?, color = ?, pinned = ?, workspace_access = ?
WHERE id = ? AND account_id = ?;

-- name: SidebarGroupHasActiveWork :one
SELECT CAST(EXISTS (
  SELECT 1 FROM conversations c WHERE c.account_id = ? AND c.group_id = ?
    AND (EXISTS(SELECT 1 FROM runs r WHERE r.conversation_id=c.id AND r.state IN ('queued','running'))
      OR EXISTS(SELECT 1 FROM context_operations o WHERE o.conversation_id=c.id AND o.state='running'))
) AS INTEGER);

-- name: ResetSidebarGroupWorkingDirectory :exec
UPDATE conversations SET cwd = 'local:///mnt/space' WHERE account_id = ? AND group_id = ?;

-- name: SidebarGroupConversationIDs :many
SELECT id FROM conversations WHERE account_id = ? AND group_id = ?;

-- name: ClearSidebarGroupConversations :exec
UPDATE conversations SET group_id = '', cwd = 'local:///mnt/space' WHERE account_id = ? AND group_id = ?;

-- name: DeleteSidebarGroup :exec
DELETE FROM sidebar_groups WHERE account_id = ? AND id = ?;

-- name: MoveSidebarConversation :execrows
UPDATE conversations SET group_id = sqlc.arg(group_id),
cwd = CASE WHEN group_id <> sqlc.arg(group_id) THEN 'local:///mnt/space' ELSE cwd END,
manual_order = (
  SELECT coalesce(min(c.manual_order), 0) - 1 FROM conversations c WHERE c.account_id = sqlc.arg(account_id)
)
WHERE conversations.id = sqlc.arg(id) AND conversations.account_id = sqlc.arg(account_id) AND kind = 'ordinary' AND archived = 0 AND temporary=0;

-- name: SetSidebarGroupPosition :execrows
UPDATE sidebar_groups SET position = ? WHERE id = ? AND account_id = ?;

-- name: SetSidebarConversationPosition :execrows
UPDATE conversations SET manual_order = ? WHERE id = ? AND account_id = ? AND kind = 'ordinary' AND archived = 0 AND temporary=0;

-- name: FindConversationCreateRequest :one
SELECT conversation_id, project_id, title, temporary FROM conversation_create_requests WHERE account_id = ? AND request_id = ?;

-- name: SaveConversationCreateRequest :exec
INSERT INTO conversation_create_requests(account_id, request_id, conversation_id, project_id, title, temporary) VALUES (?, ?, ?, ?, ?, ?);
