ALTER TABLE audit_entries ADD COLUMN actor_name TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_entries ADD COLUMN identity_name TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_entries ADD COLUMN target_name TEXT NOT NULL DEFAULT '';
