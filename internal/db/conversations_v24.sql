ALTER TABLE automations ADD COLUMN kind TEXT NOT NULL DEFAULT 'cron' CHECK(kind IN ('cron', 'inbox', 'imap'));
ALTER TABLE automations ADD COLUMN inbox_token_hash BLOB NOT NULL DEFAULT X'';
ALTER TABLE automations ADD COLUMN trigger_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE automations ADD COLUMN imap_host TEXT NOT NULL DEFAULT '';
ALTER TABLE automations ADD COLUMN imap_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automations ADD COLUMN imap_username TEXT NOT NULL DEFAULT '';
ALTER TABLE automations ADD COLUMN imap_mailbox TEXT NOT NULL DEFAULT '';
ALTER TABLE automations ADD COLUMN imap_password BLOB NOT NULL DEFAULT X'';
ALTER TABLE automations ADD COLUMN imap_uid_validity INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automations ADD COLUMN imap_last_uid INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automations ADD COLUMN imap_next_check_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automations ADD COLUMN imap_last_checked_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automations ADD COLUMN imap_error TEXT NOT NULL DEFAULT '';

ALTER TABLE automation_runs ADD COLUMN next_attempt_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX automation_pending_runs ON automation_runs(next_attempt_at, scheduled_at, id) WHERE delivered=0;

CREATE TABLE automation_messages (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE REFERENCES automation_runs(id) ON DELETE CASCADE,
  automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
  source_key TEXT NOT NULL,
  sender TEXT NOT NULL,
  subject TEXT NOT NULL,
  body TEXT NOT NULL,
  body_status TEXT NOT NULL,
  raw_json TEXT NOT NULL,
  UNIQUE(automation_id, source_key)
);

CREATE INDEX automation_message_order ON automation_messages(automation_id, sequence DESC);
