CREATE TABLE special_files (
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  path TEXT NOT NULL,
  digest TEXT REFERENCES blobs(digest),
  mode INTEGER NOT NULL,
  modified_at INTEGER NOT NULL,
  PRIMARY KEY (account_id, kind, path)
);
CREATE INDEX special_files_digest ON special_files(digest);

CREATE TABLE special_legacy_paths (
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  old_path TEXT NOT NULL,
  kind TEXT NOT NULL,
  path TEXT NOT NULL,
  PRIMARY KEY (account_id, old_path)
);

INSERT INTO special_legacy_paths (account_id, old_path, kind, path)
SELECT f.account_id, f.path,
  CASE WHEN f.path='/AGENTS.md' AND EXISTS (
    SELECT 1 FROM files o WHERE o.account_id=f.account_id AND o.path='/AGENTS.override.md' AND o.digest IS NOT NULL
  ) THEN 'legacy_instructions' ELSE 'instructions' END, '/AGENTS.md'
FROM files f WHERE f.path IN ('/AGENTS.md', '/AGENTS.override.md') AND f.digest IS NOT NULL;

INSERT INTO special_legacy_paths (account_id, old_path, kind, path)
SELECT account_id, path, 'skills', substr(path, length('/.agents/skills')+1)
FROM files WHERE path >= '/.agents/skills/' AND path < '/.agents/skills0';

INSERT INTO special_legacy_paths (account_id, old_path, kind, path)
SELECT account_id, path, 'stickers', substr(path, length('/.agents/stickers')+1)
FROM files WHERE path >= '/.agents/stickers/' AND path < '/.agents/stickers0';

INSERT INTO special_files (account_id, kind, path, digest, mode, modified_at)
SELECT f.account_id, l.kind, l.path, f.digest, f.mode, f.modified_at
FROM files f JOIN special_legacy_paths l ON f.account_id=l.account_id AND f.path=l.old_path;

DELETE FROM files WHERE EXISTS (
  SELECT 1 FROM special_legacy_paths l WHERE l.account_id=files.account_id AND l.old_path=files.path
);
DELETE FROM files WHERE digest IS NULL AND path IN ('/.agents/skills','/.agents/stickers');

CREATE TABLE trash_items (
  account_id TEXT NOT NULL REFERENCES account_owners(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  kind TEXT NOT NULL,
  path TEXT NOT NULL,
  directory INTEGER NOT NULL,
  size INTEGER NOT NULL,
  deleted_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  PRIMARY KEY (account_id, id)
);
CREATE INDEX trash_items_expiry ON trash_items(expires_at);

CREATE TABLE trash_files (
  account_id TEXT NOT NULL,
  item_id TEXT NOT NULL,
  path TEXT NOT NULL,
  digest TEXT REFERENCES blobs(digest),
  mode INTEGER NOT NULL,
  modified_at INTEGER NOT NULL,
  PRIMARY KEY (account_id, item_id, path),
  FOREIGN KEY (account_id, item_id) REFERENCES trash_items(account_id, id) ON DELETE CASCADE
);
CREATE INDEX trash_files_digest ON trash_files(digest);

CREATE VIEW active_files AS
SELECT account_id, '' AS kind, path, digest, mode, modified_at FROM files
UNION ALL
SELECT account_id, kind, path, digest, mode, modified_at FROM special_files;

CREATE VIEW storage_refs AS
SELECT account_id, digest, NULL AS expires_at FROM active_files WHERE digest IS NOT NULL
UNION ALL
SELECT f.account_id, f.digest, t.expires_at FROM trash_files f
JOIN trash_items t ON t.account_id=f.account_id AND t.id=f.item_id
WHERE f.digest IS NOT NULL;
