-- name: AgentAutomations :many
SELECT * FROM automations WHERE account_id=? ORDER BY title,id;

-- name: AgentAutomation :one
SELECT * FROM automations WHERE id=? AND account_id=?;

-- name: InsertAgentAutomation :one
INSERT INTO automations(id,account_id,kind,title,expression,prompt,next_at,enabled,inbox_token_hash,inbox_token_ciphertext,imap_host,imap_port,imap_username,imap_mailbox,imap_password)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING *;

-- name: UpdateAgentAutomation :one
UPDATE automations SET title=sqlc.arg(title),expression=sqlc.arg(expression),prompt=sqlc.arg(prompt),next_at=sqlc.arg(next_at),enabled=sqlc.arg(enabled),
  imap_host=sqlc.arg(imap_host),imap_port=sqlc.arg(imap_port),imap_username=sqlc.arg(imap_username),
  imap_mailbox=sqlc.arg(imap_mailbox),imap_password=coalesce(sqlc.arg(imap_password), X''),
  trigger_revision=trigger_revision+sqlc.arg(revision_change),
  imap_next_check_at=CASE WHEN sqlc.arg(revision_change)=1 THEN 0 ELSE imap_next_check_at END,
  imap_uid_validity=CASE WHEN sqlc.arg(reset_poll)=1 THEN 0 ELSE imap_uid_validity END,
  imap_last_uid=CASE WHEN sqlc.arg(reset_poll)=1 THEN 0 ELSE imap_last_uid END,
  imap_last_checked_at=CASE WHEN sqlc.arg(reset_poll)=1 THEN 0 ELSE imap_last_checked_at END,
  imap_error=CASE WHEN sqlc.arg(reset_poll)=1 THEN '' ELSE imap_error END
WHERE id=sqlc.arg(id) AND account_id=sqlc.arg(account_id) RETURNING *;

-- name: DeleteAgentAutomation :execrows
DELETE FROM automations WHERE id=? AND account_id=?;

-- name: DueAgentAutomations :many
SELECT id,account_id,expression,prompt,next_at FROM automations
WHERE kind='cron' AND enabled=1 AND next_at>0 AND next_at<=? ORDER BY next_at,id LIMIT 64;

-- name: InsertAgentAutomationRun :exec
INSERT INTO automation_runs(id,automation_id,account_id,prompt,scheduled_at) VALUES(?,?,?,?,?);

-- name: InsertManualAgentAutomationRun :exec
INSERT INTO automation_runs(id,automation_id,account_id,prompt,scheduled_at) VALUES(?,?,?,?,?)
ON CONFLICT(id) DO NOTHING;

-- name: AdvanceAgentAutomation :exec
UPDATE automations SET next_at=? WHERE id=?;

-- name: UndeliveredAgentAutomationRuns :many
SELECT r.id,r.account_id FROM automation_runs r WHERE r.delivered=0 AND r.next_attempt_at<=?
AND NOT EXISTS(SELECT 1 FROM automation_messages m WHERE m.id=r.id AND m.deleted_at>0)
ORDER BY r.scheduled_at,r.id LIMIT 64;

-- name: UndeliveredAgentAutomationRun :one
SELECT r.account_id,r.prompt FROM automation_runs r WHERE r.id=? AND r.delivered=0
AND NOT EXISTS(SELECT 1 FROM automation_messages m WHERE m.id=r.id AND m.deleted_at>0);

-- name: DeliverAgentAutomationRun :exec
UPDATE automation_runs SET delivered=1 WHERE id=?;

-- name: RetryAgentAutomationRun :exec
UPDATE automation_runs SET next_attempt_at=? WHERE id=? AND delivered=0;

-- name: AutomationInbox :one
SELECT id,account_id,prompt,enabled,inbox_token_hash FROM automations WHERE id=? AND kind='inbox';

-- name: AutomationInboxCredential :one
SELECT inbox_token_hash,inbox_token_ciphertext FROM automations WHERE id=? AND account_id=? AND kind='inbox';

-- name: UpdateAutomationInboxToken :exec
UPDATE automations SET inbox_token_hash=?,inbox_token_ciphertext=? WHERE id=? AND account_id=? AND kind='inbox';

-- name: AutomationMessageBySource :one
SELECT id,raw_json,payload_digest FROM automation_messages WHERE automation_id=? AND source_key=?;

-- name: InsertAutomationMessage :exec
INSERT INTO automation_messages(id,automation_id,source_key,sender,subject,topic,body,body_status,raw_json,payload_digest)
VALUES(?,?,?,?,?,?,?,?,?,?);

-- name: ListAutomationMessages :many
SELECT m.sequence,m.id,m.sender,m.subject,m.topic,m.body,m.body_status,m.raw_json,m.read_at,r.scheduled_at,r.delivered,
  CAST(coalesce(e.delivered,0) AS INTEGER) AS read_by_clara
FROM automation_messages m JOIN automation_runs r ON r.id=m.id JOIN automations a ON a.id=m.automation_id
LEFT JOIN resident_agents ca ON ca.account_id=a.account_id
LEFT JOIN resident_events e ON e.id=ca.id||':automation:'||m.id AND e.agent_id=ca.id AND e.kind='automation'
WHERE a.account_id=sqlc.arg(account_id) AND m.automation_id=sqlc.arg(automation_id) AND m.deleted_at=0
AND (sqlc.arg(before)=0 OR m.sequence<sqlc.arg(before))
ORDER BY m.sequence DESC LIMIT sqlc.arg(page_limit);

-- name: VisibleAutomationMessage :one
SELECT m.id FROM automation_messages m JOIN automations a ON a.id=m.automation_id
WHERE m.id=sqlc.arg(id) AND m.automation_id=sqlc.arg(automation_id) AND a.account_id=sqlc.arg(account_id) AND m.deleted_at=0;

-- name: AutomationMessageForDeletion :one
SELECT m.raw_json,m.payload_digest,m.deleted_at,r.delivered
FROM automation_messages m JOIN automation_runs r ON r.id=m.id JOIN automations a ON a.id=m.automation_id
WHERE m.id=sqlc.arg(id) AND m.automation_id=sqlc.arg(automation_id) AND a.account_id=sqlc.arg(account_id);

-- name: DeleteAutomationMessageContent :exec
UPDATE automation_messages SET deleted_at=?,payload_digest=?,sender='',subject='',topic='',body='',body_status='',raw_json=''
WHERE id=?;

-- name: DeleteAutomationRunPrompt :exec
UPDATE automation_runs SET prompt='' WHERE id=?;

-- name: DueAutomationIMAPPolls :many
SELECT id,account_id,trigger_revision,imap_host,imap_port,imap_username,imap_mailbox,imap_password,
       imap_uid_validity,imap_last_uid,imap_next_check_at
FROM automations WHERE kind='imap' AND enabled=1 AND imap_next_check_at<=?
ORDER BY imap_next_check_at, id;

-- name: UpdateAutomationIMAPPoll :exec
UPDATE automations SET imap_uid_validity=?,imap_last_uid=?,imap_next_check_at=?,imap_last_checked_at=?,imap_error=? WHERE id=?;
