DROP VIEW conversation_memory_scope;
CREATE VIEW conversation_memory_scope AS
SELECT id, account_id, CAST(CASE WHEN temporary = 1 THEN id ELSE '' END AS TEXT) AS memory_scope
FROM conversations;

CREATE TABLE project_instruction_migrations (
  project_id TEXT PRIMARY KEY REFERENCES sidebar_groups(id) ON DELETE CASCADE,
  body TEXT NOT NULL
);
INSERT INTO project_instruction_migrations (project_id, body)
SELECT id, instructions FROM sidebar_groups WHERE instructions <> '';

ALTER TABLE sidebar_groups DROP COLUMN instructions;
ALTER TABLE sidebar_groups DROP COLUMN memory_mode;
