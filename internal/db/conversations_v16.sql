ALTER TABLE conversations ADD COLUMN branch_source_id TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN branch_source_title TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN branch_after_message_sequence INTEGER NOT NULL DEFAULT 0;

CREATE TEMP TABLE branch_history_migration (
  branch_id TEXT PRIMARY KEY,
  source_id TEXT NOT NULL,
  source_title TEXT NOT NULL,
  after_message_sequence INTEGER NOT NULL
);

-- A copied message ID starts with the new chat ID and retains the immediate source message ID.
INSERT INTO branch_history_migration
SELECT copied.conversation_id, min(source.id), min(source.title), max(copied.sequence)
FROM messages copied
JOIN conversations branch ON branch.id=copied.conversation_id
JOIN messages original ON original.id=substr(copied.id, length(branch.id)+2)
JOIN conversations source ON source.id=original.conversation_id AND source.account_id=branch.account_id
WHERE copied.turn_id='' AND original.sequence<copied.sequence AND original.role=copied.role
  AND substr(copied.id, 1, length(branch.id)+1)=branch.id || ':'
  AND branch.kind='ordinary' AND source.kind='ordinary' AND branch.id<>source.id
GROUP BY copied.conversation_id
HAVING count(DISTINCT source.id)=1;

UPDATE conversations
SET (branch_source_id, branch_source_title, branch_after_message_sequence) = (
  SELECT source_id, source_title, after_message_sequence FROM branch_history_migration WHERE branch_id=conversations.id
)
WHERE id IN (SELECT branch_id FROM branch_history_migration);

DROP TABLE branch_history_migration;
