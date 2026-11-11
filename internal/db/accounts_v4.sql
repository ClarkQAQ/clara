ALTER TABLE account_preferences ADD COLUMN composer TEXT;
ALTER TABLE account_preferences ADD COLUMN composer_version INTEGER NOT NULL DEFAULT 0;
