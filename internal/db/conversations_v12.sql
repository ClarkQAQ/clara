ALTER TABLE conversations ADD COLUMN locked INTEGER NOT NULL DEFAULT 0 CHECK(locked IN (0, 1));
ALTER TABLE conversations ADD COLUMN read_sequence INTEGER NOT NULL DEFAULT 0;

CREATE INDEX sidebar_assistant_replies ON messages(conversation_id, sequence DESC) WHERE role='assistant';

CREATE VIEW sidebar_replies AS
SELECT m.conversation_id, m.sequence, m.body
FROM messages m
WHERE m.role='assistant' AND (
  EXISTS (
    SELECT 1 FROM turns t
    WHERE t.id=m.turn_id AND t.conversation_id=m.conversation_id AND t.state='completed'
  )
  OR (m.channel_id='web' AND EXISTS (SELECT 1 FROM resident_agents a WHERE a.id=m.conversation_id))
);

UPDATE conversations
SET read_sequence=coalesce((
  SELECT max(r.sequence) FROM sidebar_replies r WHERE r.conversation_id=conversations.id
), 0);
