ALTER TABLE messages ADD COLUMN source_agent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN source_name TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN callback TEXT NOT NULL DEFAULT '';
ALTER TABLE submissions ADD COLUMN source_agent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE submissions ADD COLUMN source_name TEXT NOT NULL DEFAULT '';

CREATE TABLE delegations (
  id TEXT PRIMARY KEY,
  source_agent_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  source_run_id TEXT NOT NULL,
  call_id TEXT NOT NULL,
  request_hash TEXT NOT NULL,
  target_id TEXT NOT NULL,
  target_title TEXT NOT NULL,
  message_id TEXT NOT NULL UNIQUE,
  turn_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  result TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE(source_run_id,call_id)
);
CREATE INDEX delegations_turn ON delegations(turn_id,status);
CREATE INDEX delegations_target ON delegations(target_id,status);

CREATE TABLE question_waits (
  turn_id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  call_id TEXT NOT NULL,
  sequence INTEGER NOT NULL REFERENCES events(sequence) ON DELETE CASCADE
);
