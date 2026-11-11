ALTER TABLE sidebar_groups ADD COLUMN icon TEXT NOT NULL DEFAULT 'folder';
ALTER TABLE sidebar_groups ADD COLUMN color TEXT NOT NULL DEFAULT '';
ALTER TABLE sidebar_groups ADD COLUMN memory_mode TEXT NOT NULL DEFAULT 'default' CHECK (memory_mode IN ('default', 'project'));
ALTER TABLE sidebar_groups ADD COLUMN instructions TEXT NOT NULL DEFAULT '';
ALTER TABLE sidebar_groups ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1));
ALTER TABLE sidebar_groups ADD COLUMN workspace_access INTEGER NOT NULL DEFAULT 1 CHECK (workspace_access IN (0, 1));

CREATE INDEX conversations_account_group ON conversations(account_id, group_id);

CREATE VIEW conversation_memory_scope AS
SELECT c.id, c.account_id, CAST(CASE WHEN g.memory_mode = 'project' THEN g.id ELSE '' END AS TEXT) AS memory_scope
FROM conversations c LEFT JOIN sidebar_groups g ON g.account_id = c.account_id AND g.id = c.group_id;

CREATE TABLE conversation_create_requests (
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  request_id TEXT NOT NULL,
  conversation_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  title TEXT NOT NULL,
  PRIMARY KEY (account_id, request_id)
);
