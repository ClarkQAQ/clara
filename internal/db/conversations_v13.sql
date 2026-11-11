ALTER TABLE conversations ADD COLUMN temporary INTEGER NOT NULL DEFAULT 0 CHECK(temporary IN (0, 1));
ALTER TABLE conversation_create_requests ADD COLUMN temporary INTEGER NOT NULL DEFAULT 0 CHECK(temporary IN (0, 1));

CREATE INDEX temporary_conversations_by_activity ON conversations(updated_at) WHERE temporary=1;
CREATE INDEX temporary_create_requests_by_conversation ON conversation_create_requests(conversation_id) WHERE temporary=1;

DROP VIEW conversation_memory_scope;
CREATE VIEW conversation_memory_scope AS
SELECT c.id, c.account_id, CAST(CASE
  WHEN c.temporary=1 THEN c.id
  WHEN g.memory_mode='project' THEN g.id
  ELSE ''
END AS TEXT) AS memory_scope
FROM conversations c LEFT JOIN sidebar_groups g ON g.account_id=c.account_id AND g.id=c.group_id;

CREATE TRIGGER clear_temporary_create_title AFTER DELETE ON conversations WHEN OLD.temporary=1
BEGIN
  UPDATE conversation_create_requests SET title=''
  WHERE account_id=OLD.account_id AND conversation_id=OLD.id AND temporary=1;
END;
