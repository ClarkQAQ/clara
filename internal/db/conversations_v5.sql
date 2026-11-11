ALTER TABLE conversations ADD COLUMN queue_paused INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN queue_version INTEGER NOT NULL DEFAULT 0;
CREATE TABLE submissions (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  turn_id TEXT NOT NULL DEFAULT '',
  role TEXT NOT NULL DEFAULT 'user',
  body TEXT NOT NULL,
  reply_to TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT '[]',
  draft TEXT NOT NULL DEFAULT '',
  skills TEXT NOT NULL DEFAULT '[]',
  mode TEXT NOT NULL CHECK(mode IN ('steer','queue')),
  status TEXT NOT NULL CHECK(status IN ('queued','steering','delivered','removed')),
  fingerprint TEXT NOT NULL DEFAULT '',
  model_alias TEXT NOT NULL DEFAULT '',
  reasoning_effort TEXT NOT NULL DEFAULT '',
  plan_mode INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX submissions_pending ON submissions(conversation_id, status, sequence);
CREATE TABLE queue_operations (
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  request_id TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  result TEXT NOT NULL,
  PRIMARY KEY(conversation_id, request_id)
);
