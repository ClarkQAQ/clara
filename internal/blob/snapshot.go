package blob

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path"
	"time"
)

// SnapshotSpecial copies an active special file into ordinary storage within a
// transaction that has attached the files database.
func (s *Store) SnapshotSpecial(ctx context.Context, tx *sql.Tx, account string, kind Scope, from, to string) error {
	if kind == Space {
		return fs.ErrInvalid
	}
	source, err := s.Scope(kind).clean(from)
	if err != nil {
		return err
	}
	destination, err := Clean(to)
	if err != nil {
		return err
	}
	if source == "/" || source != from || destination == "/" || destination != to {
		return fs.ErrInvalid
	}
	var digest string
	var size int64
	var mode fs.FileMode
	err = tx.QueryRowContext(ctx, `SELECT digest,size,mode FROM files.special_files JOIN files.blobs USING(digest)
	WHERE account_id=? AND kind=? AND path=?`, account, kind, source).Scan(&digest, &size, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		return fs.ErrNotExist
	}
	if err != nil {
		return err
	}
	var present bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM files.files WHERE account_id=? AND path=?)", account, destination).Scan(&present); err != nil {
		return err
	}
	if present {
		return fs.ErrExist
	}
	now := time.Now().UnixMilli()
	if s.quota > 0 && size > 0 {
		used, err := storageUsageIn(ctx, tx, "files.", account, now)
		if err != nil {
			return err
		}
		if size > s.quota-used {
			return ErrQuota
		}
	}
	if err := snapshotDirs(ctx, tx, account, path.Dir(destination), now); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO files.files (account_id,path,digest,mode,modified_at) VALUES(?,?,?,?,?)",
		account, destination, digest, mode, now)
	return err
}

func snapshotDirs(ctx context.Context, tx *sql.Tx, account, name string, now int64) error {
	if name == "/" {
		return nil
	}
	if err := snapshotDirs(ctx, tx, account, path.Dir(name), now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO files.files (account_id,path,digest,mode,modified_at) VALUES(?,?,NULL,?,?)
	ON CONFLICT DO NOTHING`, account, name, fs.ModeDir|0755, now); err != nil {
		return err
	}
	var mode fs.FileMode
	if err := tx.QueryRowContext(ctx, "SELECT mode FROM files.files WHERE account_id=? AND path=?", account, name).Scan(&mode); err != nil {
		return err
	}
	if !mode.IsDir() {
		return fs.ErrInvalid
	}
	return nil
}
