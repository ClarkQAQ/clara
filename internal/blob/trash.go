package blob

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path"
	"time"

	"clara-code/pkg/util/id"
)

var ErrDirectoryNotEmpty = errors.New("directory is not empty")

type TrashItem struct {
	ID        string
	Scope     Scope
	Path      string
	Directory bool
	Size      int64
	DeletedAt time.Time
	ExpiresAt time.Time
}

func (s *Store) TrashRetention() time.Duration { return s.retention }

func (s *ScopedStore) Remove(ctx context.Context, account, name string, recursive bool) error {
	name, err := s.mutableTree(name)
	if err != nil {
		return err
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		entry, err := s.stat(ctx, tx, account, name)
		if err != nil {
			return err
		}
		if entry.Mode.IsDir() && !recursive {
			var hasChildren bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_files WHERE account_id=? AND kind=? AND path>=? AND path<?)`,
				account, s.kind, name+"/", name+"0").Scan(&hasChildren)
			if err != nil {
				return err
			}
			if hasChildren {
				return ErrDirectoryNotEmpty
			}
		}
		return s.removeTree(ctx, tx, account, entry)
	})
}

func (s *ScopedStore) removeTree(ctx context.Context, tx *sql.Tx, account string, entry Entry) error {
	where, args := s.filter(account, treeArgs(entry.Path)...)
	now := time.Now()
	if s.kind == Space {
		if err := s.trashTree(ctx, tx, account, entry, now, where, args); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, "UPDATE blobs SET touched_at=? WHERE digest IN (SELECT digest FROM "+s.table()+
		" WHERE "+where+" AND "+subtree+")", append([]any{now.UnixMilli()}, args...)...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM "+s.table()+" WHERE "+where+" AND "+subtree, args...)
	return err
}

func (s *ScopedStore) trashTree(ctx context.Context, tx *sql.Tx, account string, entry Entry, now time.Time, where string, args []any) error {
	size := entry.Size
	if entry.Mode.IsDir() {
		var err error
		size, err = s.treeSize(ctx, tx, account, entry.Path)
		if err != nil {
			return err
		}
	}
	key := id.New("trash")
	if _, err := tx.ExecContext(ctx, `INSERT INTO trash_items (account_id,id,kind,path,directory,size,deleted_at,expires_at)
	VALUES(?,?,?,?,?,?,?,?)`, account, key, s.kind, entry.Path, entry.Mode.IsDir(), size, now.UnixMilli(), now.Add(s.retention).UnixMilli()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO trash_files (account_id,item_id,path,digest,mode,modified_at)
	SELECT account_id,?,path,digest,mode,modified_at FROM files WHERE `+where+" AND "+subtree,
		append([]any{key}, args...)...)
	return err
}

func (s *Store) ListTrash(ctx context.Context, account, cursor string, limit int) ([]TrashItem, error) {
	if limit < 1 || limit > 1001 || len(cursor) > 128 {
		return nil, fs.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,path,directory,size,deleted_at,expires_at FROM trash_items
	WHERE account_id=? AND kind='' AND expires_at>? AND (?='' OR id<?) ORDER BY id DESC LIMIT ?`,
		account, time.Now().UnixMilli(), cursor, cursor, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []TrashItem
	for rows.Next() {
		var item TrashItem
		var deletedAt, expiresAt int64
		if err := rows.Scan(&item.ID, &item.Scope, &item.Path, &item.Directory, &item.Size, &deletedAt, &expiresAt); err != nil {
			return nil, err
		}
		item.DeletedAt = time.UnixMilli(deletedAt)
		item.ExpiresAt = time.UnixMilli(expiresAt)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) RestoreTrash(ctx context.Context, account, key string) error {
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx, `SELECT path FROM trash_items WHERE account_id=? AND id=? AND kind='' AND expires_at>?`,
			account, key, time.Now().UnixMilli()).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return fs.ErrNotExist
		}
		if err != nil {
			return err
		}
		if _, err := s.mutableTree(name); err != nil {
			return err
		}
		if err := s.checkMissing(ctx, tx, account, name); err != nil {
			return err
		}
		if err := s.makeDirs(ctx, tx, account, path.Dir(name), 0755); err != nil {
			if errors.Is(err, fs.ErrInvalid) {
				return fs.ErrExist
			}
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO files (account_id,path,digest,mode,modified_at)
		SELECT account_id,path,digest,mode,modified_at FROM trash_files WHERE account_id=? AND item_id=?`, account, key)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM trash_items WHERE account_id=? AND id=?", account, key)
		return err
	})
}

func (s *Store) PurgeTrash(ctx context.Context, account, key string) error {
	return s.purgeTrash(ctx, time.Now(), true, "account_id=? AND id=? AND kind=''", account, key)
}

func (s *Store) ClearTrash(ctx context.Context, account string) error {
	return s.purgeTrash(ctx, time.Now(), false, "account_id=? AND kind=''", account)
}

func (s *Store) PurgeExpiredTrash(ctx context.Context, now time.Time) error {
	return s.purgeTrash(ctx, now, false, "expires_at<=?", now.UnixMilli())
}

func (s *Store) purgeTrash(ctx context.Context, now time.Time, required bool, where string, args ...any) error {
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE blobs SET touched_at=? WHERE digest IN (
		SELECT digest FROM trash_files WHERE (account_id,item_id) IN (SELECT account_id,id FROM trash_items WHERE `+where+"))",
			append([]any{now.UnixMilli()}, args...)...)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "DELETE FROM trash_items WHERE "+where, args...)
		if required {
			return affected(result, err, fs.ErrNotExist)
		}
		return err
	})
}

func (s *Store) CleanUnreferenced(ctx context.Context, before time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	const unreferenced = `touched_at<?
	AND NOT EXISTS (SELECT 1 FROM files WHERE files.digest=blobs.digest)
	AND NOT EXISTS (SELECT 1 FROM special_files WHERE special_files.digest=blobs.digest)
	AND NOT EXISTS (SELECT 1 FROM trash_files WHERE trash_files.digest=blobs.digest)`
	rows, err := s.db.QueryContext(ctx, "SELECT digest FROM blobs WHERE "+unreferenced+" LIMIT 256", before.UnixMilli())
	if err != nil {
		return err
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, key)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failures error
	if backend, ok := s.backend.(local); ok {
		failures = backend.cleanTemps(before)
	}
	for _, key := range keys {
		err := s.db.Transaction(ctx, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, "DELETE FROM blobs WHERE digest=? AND "+unreferenced, key, before.UnixMilli())
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if count == 0 || err != nil {
				return err
			}
			return s.backend.remove(ctx, key)
		})
		failures = errors.Join(failures, err)
	}
	return failures
}
