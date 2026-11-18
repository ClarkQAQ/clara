CREATE TABLE agent_context_run_usage (
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL,
  calls INTEGER NOT NULL,
  reported_calls INTEGER NOT NULL,
  input_tokens INTEGER NOT NULL,
  output_tokens INTEGER NOT NULL,
  total_tokens INTEGER NOT NULL,
  cache_read_tokens INTEGER NOT NULL,
  cache_reported_calls INTEGER NOT NULL,
  PRIMARY KEY(conversation_id, run_id)
);

CREATE INDEX context_finished_turns ON turns(conversation_id, finished_at DESC) WHERE finished_at>0;
CREATE INDEX context_finished_resident_runs ON resident_runs(conversation_id, finished_at DESC) WHERE finished_at>0;

CREATE TRIGGER context_usage_turn_deleted AFTER DELETE ON turns BEGIN
  DELETE FROM agent_context_run_usage WHERE conversation_id=OLD.conversation_id AND run_id=OLD.id;
END;
CREATE TRIGGER context_usage_resident_run_deleted AFTER DELETE ON resident_runs BEGIN
  DELETE FROM agent_context_run_usage WHERE conversation_id=OLD.conversation_id AND run_id=OLD.id;
END;
CREATE TRIGGER context_usage_floor_advanced AFTER UPDATE OF context_floor ON conversations
WHEN NEW.context_floor>OLD.context_floor BEGIN
  DELETE FROM agent_context_run_usage WHERE conversation_id=NEW.id;
END;
