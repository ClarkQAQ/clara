
CREATE TABLE devices (
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  alias TEXT NOT NULL,
  address TEXT NOT NULL,
  username TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  checked_at INTEGER NOT NULL DEFAULT 0,
  connected INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (account_id, alias)
);
