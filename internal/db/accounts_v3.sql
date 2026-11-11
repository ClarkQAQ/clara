CREATE TABLE account_preferences (
  account_id TEXT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
  appearance TEXT,
  sidebar TEXT,
  appearance_version INTEGER NOT NULL DEFAULT 0,
  sidebar_version INTEGER NOT NULL DEFAULT 0
);
