ALTER TABLE automation_messages ADD COLUMN topic TEXT NOT NULL DEFAULT '';
ALTER TABLE automation_messages ADD COLUMN read_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automation_messages ADD COLUMN deleted_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automation_messages ADD COLUMN payload_digest BLOB NOT NULL DEFAULT X'';

UPDATE automation_messages SET topic=CASE WHEN json_valid(raw_json) THEN
  CASE WHEN json_type(raw_json,'$.topic')='text' THEN json_extract(raw_json,'$.topic') ELSE '' END
  ELSE '' END
WHERE raw_json<>'';

DROP INDEX automation_message_order;
CREATE INDEX automation_message_order ON automation_messages(automation_id, sequence DESC) WHERE deleted_at=0;
