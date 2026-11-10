
CREATE TABLE conversations (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('ordinary','clara')),
  archived INTEGER NOT NULL DEFAULT 0,
  hide_details INTEGER NOT NULL DEFAULT 1,
  cwd TEXT NOT NULL DEFAULT 'local:///',
  plan_mode INTEGER NOT NULL DEFAULT 0,
  seed BLOB,
  stream_floor INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX account_clara ON conversations(account_id) WHERE kind = 'clara';
CREATE INDEX conversations_account ON conversations(account_id, updated_at DESC);

CREATE TABLE messages (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  turn_id TEXT NOT NULL,
  role TEXT NOT NULL,
  body TEXT NOT NULL,
  reply_to TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL
);
CREATE INDEX messages_conversation ON messages(conversation_id, sequence);

CREATE TABLE turns (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  state TEXT NOT NULL CHECK (state IN ('queued','running','completed','failed','stopped','interrupted')),
  error TEXT NOT NULL DEFAULT '',
  acknowledged INTEGER NOT NULL DEFAULT 0,
  started_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0,
  checkpoint BLOB
);
CREATE UNIQUE INDEX active_turn ON turns(conversation_id) WHERE state IN ('queued','running');

CREATE TABLE turn_inputs (
  turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
  message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  delivered INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (turn_id, message_id)
);

CREATE TABLE events (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  turn_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX events_conversation ON events(conversation_id, sequence);

CREATE TABLE automations (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  expression TEXT NOT NULL,
  prompt TEXT NOT NULL,
  next_at INTEGER NOT NULL,
  enabled INTEGER NOT NULL
);

CREATE TABLE automation_runs (
  id TEXT PRIMARY KEY,
  automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  prompt TEXT NOT NULL,
  scheduled_at INTEGER NOT NULL,
  delivered INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE channel_bindings (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  platform TEXT NOT NULL CHECK(platform IN ('telegram','wecom','wechat')),
  peer TEXT NOT NULL,
  credential BLOB NOT NULL,
  credential_hash TEXT NOT NULL,
  enabled INTEGER NOT NULL,
  cursor TEXT NOT NULL DEFAULT '',
  UNIQUE(platform, credential_hash)
);

CREATE TABLE channel_inputs (
  message_id TEXT PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  binding_id TEXT NOT NULL REFERENCES channel_bindings(id) ON DELETE CASCADE,
  reply_key TEXT NOT NULL
);

CREATE TABLE channel_outbox (
  turn_id TEXT PRIMARY KEY REFERENCES turns(id) ON DELETE CASCADE,
  binding_id TEXT NOT NULL REFERENCES channel_bindings(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  reply_key TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'pending',
  files TEXT NOT NULL DEFAULT '[]',
  progress INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE goals (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL UNIQUE REFERENCES conversations(id) ON DELETE CASCADE,
  objective TEXT NOT NULL,
  state TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  turn_budget INTEGER NOT NULL,
  turns_used INTEGER NOT NULL DEFAULT 0,
  token_budget INTEGER NOT NULL,
  tokens_used INTEGER NOT NULL DEFAULT 0,
  last_turn TEXT NOT NULL DEFAULT ''
);

CREATE TABLE usage_months (
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  month TEXT NOT NULL,
  tokens INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(account_id, month)
);

ALTER TABLE conversations ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN color TEXT NOT NULL DEFAULT 'blue';
ALTER TABLE conversations ADD COLUMN paused INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN context_floor INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN model_alias TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN model_alias TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';
