CREATE TRIGGER goal_inserted AFTER INSERT ON goals BEGIN
  INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
  VALUES(NEW.conversation_id,'','goal.changed','',CAST(unixepoch('subsec')*1000 AS INTEGER));
END;

CREATE TRIGGER goal_updated AFTER UPDATE OF id, objective, state, summary, turn_budget, turns_used, token_budget, tokens_used ON goals
WHEN OLD.id <> NEW.id OR OLD.objective <> NEW.objective OR OLD.state <> NEW.state OR OLD.summary <> NEW.summary
  OR OLD.turn_budget <> NEW.turn_budget OR OLD.turns_used <> NEW.turns_used
  OR OLD.token_budget <> NEW.token_budget OR OLD.tokens_used <> NEW.tokens_used BEGIN
  INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
  VALUES(NEW.conversation_id,'','goal.changed','',CAST(unixepoch('subsec')*1000 AS INTEGER));
END;

CREATE TRIGGER goal_deleted AFTER DELETE ON goals
WHEN EXISTS(SELECT 1 FROM conversations WHERE id=OLD.conversation_id) BEGIN
  INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
  VALUES(OLD.conversation_id,'','goal.changed','',CAST(unixepoch('subsec')*1000 AS INTEGER));
END;
