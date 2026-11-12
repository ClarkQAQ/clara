CREATE TABLE context_operations (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  turn_id TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL CHECK (action IN ('compress','fold')),
  state TEXT NOT NULL CHECK (state IN ('running','completed','failed','stopped','interrupted')),
  after_message_sequence INTEGER NOT NULL,
  started_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX context_operations_timeline ON context_operations(conversation_id, after_message_sequence, sequence);
CREATE INDEX context_operations_active ON context_operations(conversation_id, turn_id) WHERE state='running';
CREATE UNIQUE INDEX context_operations_manual_active ON context_operations(conversation_id) WHERE state='running' AND turn_id='';
