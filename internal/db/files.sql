
CREATE TABLE blobs (
  digest TEXT PRIMARY KEY,
  checksum INTEGER NOT NULL,
  size INTEGER NOT NULL,
  touched_at INTEGER NOT NULL
);

CREATE TABLE files (
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  path TEXT NOT NULL,
  digest TEXT REFERENCES blobs(digest),
  mode INTEGER NOT NULL,
  modified_at INTEGER NOT NULL,
  PRIMARY KEY (account_id, path)
);
CREATE INDEX files_digest ON files(digest);
