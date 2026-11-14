INSERT INTO special_legacy_paths (account_id, old_path, kind, path)
SELECT account_id, path, 'memory', '/MEMORY.md'
FROM files WHERE path = '/.agents/MEMORY.md' AND digest IS NOT NULL;

INSERT INTO special_files (account_id, kind, path, digest, mode, modified_at)
SELECT f.account_id, l.kind, l.path, f.digest, f.mode, f.modified_at
FROM files f JOIN special_legacy_paths l ON f.account_id = l.account_id AND f.path = l.old_path
WHERE l.kind = 'memory';

DELETE FROM files WHERE path = '/.agents/MEMORY.md' AND digest IS NOT NULL;
