CREATE INDEX IF NOT EXISTS events_conversation_regenerated ON events(conversation_id, sequence) WHERE kind = 'timeline.regenerated';

CREATE INDEX IF NOT EXISTS messages_conversation_turn_files ON messages(conversation_id, turn_id, sequence)
WHERE role = 'attachment' OR (role = 'assistant' AND attachments NOT IN ('', '[]', 'null'));
