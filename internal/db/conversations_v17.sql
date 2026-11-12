CREATE TABLE conversation_title_jobs (
  conversation_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
  turn_id TEXT REFERENCES turns(id) ON DELETE CASCADE,
  message_id TEXT REFERENCES messages(id) ON DELETE CASCADE,
  private INTEGER NOT NULL CHECK (private IN (0, 1)),
  fallback_set INTEGER NOT NULL DEFAULT 0 CHECK (fallback_set IN (0, 1)),
  CHECK ((turn_id IS NULL) = (message_id IS NULL))
);

CREATE INDEX conversation_title_jobs_ready ON conversation_title_jobs(turn_id) WHERE turn_id IS NOT NULL;
