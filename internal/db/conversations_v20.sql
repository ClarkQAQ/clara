ALTER TABLE messages ADD COLUMN question_quote TEXT NOT NULL DEFAULT '';
ALTER TABLE submissions ADD COLUMN question_quote TEXT NOT NULL DEFAULT '';

CREATE TABLE question_requests (
  sequence INTEGER PRIMARY KEY REFERENCES events(sequence) ON DELETE CASCADE,
  turn_id TEXT NOT NULL,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  call_id TEXT NOT NULL,
  deadline_ms INTEGER NOT NULL DEFAULT 0,
  resolved_at INTEGER NOT NULL DEFAULT 0,
  answers TEXT NOT NULL DEFAULT '{}',
  UNIQUE(turn_id, call_id)
);

INSERT INTO question_requests (sequence, turn_id, conversation_id, call_id, resolved_at, answers)
SELECT w.sequence, w.turn_id, w.conversation_id, w.call_id, coalesce(a.created_at, 0), coalesce(a.body, '{}')
FROM question_waits w LEFT JOIN events a ON a.sequence = (
  SELECT sequence FROM events WHERE turn_id = w.turn_id AND kind = 'question.answered' AND sequence > w.sequence
  ORDER BY sequence LIMIT 1
);

DROP TABLE question_waits;
ALTER TABLE question_requests RENAME TO question_waits;
CREATE INDEX question_waits_pending ON question_waits(conversation_id, sequence) WHERE resolved_at = 0;
