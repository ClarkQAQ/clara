CREATE TABLE clara_message_reactions (
  message_id TEXT PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  user_emoji TEXT NOT NULL,
  clara_emoji TEXT NOT NULL,
  version INTEGER NOT NULL
) WITHOUT ROWID;

CREATE INDEX clara_message_reactions_version ON clara_message_reactions(version);

CREATE TABLE clara_message_reaction_calls (
  run_id TEXT NOT NULL REFERENCES resident_runs(id) ON DELETE CASCADE,
  call_id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  emoji TEXT NOT NULL,
  PRIMARY KEY(run_id, call_id)
) WITHOUT ROWID;
