ALTER TABLE messages ADD COLUMN feedback INTEGER NOT NULL DEFAULT 0 CHECK (feedback IN (0, 1, 2));
ALTER TABLE messages ADD COLUMN feedback_revision INTEGER NOT NULL DEFAULT 0;
UPDATE messages SET feedback = 2 WHERE disliked = 1;

CREATE TABLE message_feedback (
  id INTEGER PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  conversation_id TEXT NOT NULL,
  conversation_title TEXT NOT NULL,
  message_id TEXT NOT NULL UNIQUE,
  feedback INTEGER NOT NULL CHECK (feedback IN (0, 1, 2)),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX message_feedback_updated ON message_feedback(updated_at DESC, id DESC);
CREATE INDEX message_feedback_account ON message_feedback(account_id, updated_at DESC, id DESC);

CREATE TABLE message_feedback_snapshot_items (
  feedback_id INTEGER NOT NULL REFERENCES message_feedback(id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  turn_id TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('message', 'tool')),
  body TEXT NOT NULL CHECK (json_valid(body)),
  PRIMARY KEY(feedback_id, position)
) WITHOUT ROWID;
