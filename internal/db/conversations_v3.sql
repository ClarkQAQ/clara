CREATE TABLE sidebar_versions (
  account_id TEXT PRIMARY KEY REFERENCES account_owners(id) ON DELETE CASCADE,
  version INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE sidebar_groups (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  collapsed INTEGER NOT NULL DEFAULT 0,
  position INTEGER NOT NULL
);
CREATE INDEX sidebar_groups_account ON sidebar_groups(account_id, position);
ALTER TABLE conversations ADD COLUMN group_id TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN manual_order INTEGER NOT NULL DEFAULT 0;
UPDATE conversations SET manual_order = -updated_at;
CREATE TRIGGER conversation_manual_order AFTER INSERT ON conversations
BEGIN
  UPDATE conversations SET manual_order = (SELECT COALESCE(MIN(manual_order),0)-1 FROM conversations WHERE account_id=NEW.account_id) WHERE id=NEW.id;
END;
