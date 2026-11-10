package blob

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"path"
	"strings"
	"sync"
	"time"

	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
)

type Store struct {
	db      *db.Store
	backend backend
	mu      sync.Mutex
	maxFile int64
	quota   int64
}

type Entry struct {
	Path     string
	Mode     fs.FileMode
	Size     int64
	Modified time.Time
}

func New(ctx context.Context, database *db.Store, cfg config.Env) (*Store, error) {
	backend, err := openBackend(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Store{db: database.For(db.Files), backend: backend, maxFile: cfg.MaxFileBytes, quota: cfg.QuotaStorageBytes}, nil
}

func (s *Store) MaxFileBytes() int64 { return s.maxFile }

func Clean(name string) (string, error) {
	if !strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\x00\\") || len(name) > 4096 {
		return "", fs.ErrInvalid
	}
	var depth int
	for part := range strings.SplitSeq(name, "/") {
		switch part {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				return "", fs.ErrPermission
			}
		default:
			depth++
		}
	}
	return path.Clean(name), nil
}

func (s *Store) Stat(ctx context.Context, account, name string) (Entry, error) {
	name, err := Clean(name)
	if err != nil {
		return Entry{}, err
	}
	if name == "/" {
		return Entry{Path: "/", Mode: fs.ModeDir | 0755}, nil
	}
	row := s.db.QueryRowContext(ctx, `SELECT path, mode, coalesce(size,0), modified_at FROM files
	LEFT JOIN blobs USING(digest) WHERE account_id=? AND path=?`, account, name)
	return scanEntry(row)
}

func scanEntry(row interface{ Scan(...any) error }) (Entry, error) {
	var entry Entry
	var millis int64
	err := row.Scan(&entry.Path, &entry.Mode, &entry.Size, &millis)
	if errors.Is(err, sql.ErrNoRows) {
		err = fs.ErrNotExist
	}
	entry.Modified = time.UnixMilli(millis)
	return entry, err
}

func (s *Store) List(ctx context.Context, account, name string) ([]Entry, error) {
	info, err := s.Stat(ctx, account, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode.IsDir() {
		return nil, fs.ErrInvalid
	}
	prefix := strings.TrimSuffix(info.Path, "/") + "/"
	rows, err := s.db.QueryContext(ctx, `SELECT path, mode, coalesce(size,0), modified_at FROM files
	LEFT JOIN blobs USING(digest) WHERE account_id=? AND substr(path,1,length(?))=?
	AND instr(substr(path,length(?)+1),'/')=0 ORDER BY path LIMIT 10001`, account, prefix, prefix, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []Entry
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
		if len(entries) > 10000 {
			return nil, fmt.Errorf("directory entry limit exceeded")
		}
	}
	return entries, rows.Err()
}

func (s *Store) Read(ctx context.Context, account, name string) ([]byte, error) {
	name, err := Clean(name)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var key string
	var size int64
	var checksum uint32
	err = s.db.QueryRowContext(ctx, `SELECT digest,size,checksum FROM files JOIN blobs USING(digest)
	WHERE account_id=? AND path=?`, account, name).Scan(&key, &size, &checksum)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	body, err := s.readVerified(ctx, key, size, checksum)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("stored content missing for %q", name)
	}
	return body, err
}

func (s *Store) readVerified(ctx context.Context, key string, size int64, checksum uint32) ([]byte, error) {
	body, err := s.backend.read(ctx, key, size+1)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(body)
	if int64(len(body)) != size || crc32.ChecksumIEEE(body) != checksum || hex.EncodeToString(hash[:]) != key {
		return nil, fmt.Errorf("blob integrity check failed")
	}
	return body, nil
}

func (s *Store) Write(ctx context.Context, account, name string, body []byte, mode fs.FileMode, parents, overwrite bool) error {
	name, err := Clean(name)
	if err != nil || name == "/" || int64(len(body)) > s.maxFile {
		return fs.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := sha256.Sum256(body)
	key := hex.EncodeToString(hash[:])
	checksum, size := crc32.ChecksumIEEE(body), int64(len(body))
	now := time.Now().UnixMilli()
	// Register the candidate first so failed writes remain visible to GC.
	_, err = s.db.ExecContext(ctx, `INSERT INTO blobs VALUES(?,?,?,?)
	ON CONFLICT(digest) DO UPDATE SET touched_at=excluded.touched_at`, key, checksum, size, now)
	if err != nil {
		return err
	}
	if _, err := s.readVerified(ctx, key, size, checksum); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := s.backend.put(ctx, key, body); err != nil {
			return err
		}
		if _, err := s.readVerified(ctx, key, size, checksum); err != nil {
			return err
		}
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if parents {
			if err := makeDirs(ctx, tx, account, path.Dir(name), 0755); err != nil {
				return err
			}
		} else if err := isDirectory(ctx, tx, account, path.Dir(name)); err != nil {
			return err
		}
		var previous int64
		var oldMode fs.FileMode
		err := tx.QueryRowContext(ctx, `SELECT coalesce(size,0),mode FROM files
		LEFT JOIN blobs USING(digest) WHERE account_id=? AND path=?`, account, name).Scan(&previous, &oldMode)
		switch {
		case err == nil && (!overwrite || oldMode.IsDir()):
			return fs.ErrExist
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if s.quota > 0 {
			var used int64
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(size),0)
			FROM files JOIN blobs USING(digest) WHERE account_id=?`, account).Scan(&used); err != nil {
				return err
			}
			if used-previous+size > s.quota {
				return fmt.Errorf("account storage quota exceeded")
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO files VALUES(?,?,?,?,?)
		ON CONFLICT(account_id,path) DO UPDATE SET digest=excluded.digest,mode=excluded.mode,modified_at=excluded.modified_at`,
			account, name, key, mode.Perm(), now)
		return err
	})
}

func isDirectory(ctx context.Context, tx *sql.Tx, account, name string) error {
	if name == "/" {
		return nil
	}
	var mode fs.FileMode
	err := tx.QueryRowContext(ctx, "SELECT mode FROM files WHERE account_id=? AND path=?", account, name).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return fs.ErrNotExist
	}
	if err != nil {
		return err
	}
	if !mode.IsDir() {
		return fs.ErrInvalid
	}
	return nil
}

func makeDirs(ctx context.Context, tx *sql.Tx, account, name string, mode fs.FileMode) error {
	if name == "/" {
		return nil
	}
	if err := makeDirs(ctx, tx, account, path.Dir(name), mode); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO files VALUES(?,?,NULL,?,?)
	ON CONFLICT(account_id,path) DO NOTHING`, account, name, fs.ModeDir|mode.Perm(), time.Now().UnixMilli())
	if err != nil {
		return err
	}
	return isDirectory(ctx, tx, account, name)
}

func (s *Store) Mkdir(ctx context.Context, account, name string, mode fs.FileMode, parents bool) error {
	name, err := Clean(name)
	if err != nil {
		return err
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if parents {
			return makeDirs(ctx, tx, account, name, mode)
		}
		if name == "/" {
			return fs.ErrExist
		}
		if err := isDirectory(ctx, tx, account, path.Dir(name)); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO files VALUES(?,?,NULL,?,?)", account, name, fs.ModeDir|mode.Perm(), time.Now().UnixMilli())
		return affected(result, err, fs.ErrExist)
	})
}

func affected(result sql.Result, err, missing error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return missing
	}
	return err
}

func (s *Store) Remove(ctx context.Context, account, name string, recursive bool) error {
	name, err := Clean(name)
	if err != nil || name == "/" {
		return fs.ErrInvalid
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		prefix := name + "/"
		if !recursive {
			var children int
			err := tx.QueryRowContext(ctx, "SELECT count(*) FROM files WHERE account_id=? AND substr(path,1,length(?))=?", account, prefix, prefix).Scan(&children)
			if err != nil {
				return err
			}
			if children > 0 {
				return fmt.Errorf("directory is not empty")
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE blobs SET touched_at=? WHERE digest IN
		(SELECT digest FROM files WHERE account_id=? AND (path=? OR substr(path,1,length(?))=?))`, time.Now().UnixMilli(), account, name, prefix, prefix)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "DELETE FROM files WHERE account_id=? AND (path=? OR substr(path,1,length(?))=?)", account, name, prefix, prefix)
		return affected(result, err, fs.ErrNotExist)
	})
}

func (s *Store) Rename(ctx context.Context, account, oldName, newName string) error {
	oldName, err := Clean(oldName)
	if err != nil || oldName == "/" {
		return fs.ErrInvalid
	}
	newName, err = Clean(newName)
	if err != nil || newName == "/" || strings.HasPrefix(newName, oldName+"/") {
		return fs.ErrInvalid
	}
	if oldName == newName {
		_, err := s.Stat(ctx, account, oldName)
		return err
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if err := isDirectory(ctx, tx, account, path.Dir(newName)); err != nil {
			return err
		}
		var present int
		err := tx.QueryRowContext(ctx, "SELECT count(*) FROM files WHERE account_id=? AND path=?", account, newName).Scan(&present)
		if err != nil {
			return err
		}
		if present != 0 {
			return fs.ErrExist
		}
		prefix := oldName + "/"
		result, err := tx.ExecContext(ctx, `UPDATE files SET path=? || substr(path,length(?)+1)
		WHERE account_id=? AND (path=? OR substr(path,1,length(?))=?)`, newName, oldName, account, oldName, prefix, prefix)
		return affected(result, err, fs.ErrNotExist)
	})
}

func (s *Store) SetMetadata(ctx context.Context, account, name string, mode *fs.FileMode, modified *time.Time) error {
	name, err := Clean(name)
	if err != nil || name == "/" {
		return fs.ErrInvalid
	}
	var mask, timestamp any
	if mode != nil {
		mask = mode.Perm()
	}
	if modified != nil {
		timestamp = modified.UnixMilli()
	}
	result, err := s.db.ExecContext(ctx, `UPDATE files SET mode=coalesce((mode & ~511)|?,mode),
	modified_at=coalesce(?,modified_at) WHERE account_id=? AND path=?`, mask, timestamp, account, name)
	return affected(result, err, fs.ErrNotExist)
}

func (s *Store) CleanUnreferenced(ctx context.Context, before time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT digest FROM blobs WHERE touched_at<?
	AND NOT EXISTS (SELECT 1 FROM files WHERE files.digest=blobs.digest) LIMIT 256`, before.UnixMilli())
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
			result, err := tx.ExecContext(ctx, `DELETE FROM blobs WHERE digest=? AND touched_at<?
			AND NOT EXISTS (SELECT 1 FROM files WHERE files.digest=blobs.digest)`, key, before.UnixMilli())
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

func (s *Store) Copy(ctx context.Context, account, from, to string) error {
	from, err := Clean(from)
	if err != nil || from == "/" {
		return fs.ErrInvalid
	}
	to, err = Clean(to)
	if err != nil || to == "/" || from == to || strings.HasPrefix(to, from+"/") {
		return fs.ErrInvalid
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if err := isDirectory(ctx, tx, account, path.Dir(to)); err != nil {
			return err
		}
		var destination int
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM files WHERE account_id=? AND path=?)", account, to).Scan(&destination); err != nil {
			return err
		}
		if destination != 0 {
			return fs.ErrExist
		}
		prefix := from + "/"
		if s.quota > 0 {
			var used, extra int64
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(size),0),coalesce(sum(CASE WHEN path=? OR substr(path,1,length(?))=? THEN size ELSE 0 END),0)
			FROM files JOIN blobs USING(digest) WHERE account_id=?`, from, prefix, prefix, account).Scan(&used, &extra); err != nil {
				return err
			}
			if used+extra > s.quota {
				return fmt.Errorf("account storage quota exceeded")
			}
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO files(account_id,path,digest,mode,modified_at)
		SELECT account_id,? || substr(path,length(?)+1),digest,mode,? FROM files
		WHERE account_id=? AND (path=? OR substr(path,1,length(?))=?)`, to, from, time.Now().UnixMilli(), account, from, prefix, prefix)
		return affected(result, err, fs.ErrNotExist)
	})
}

func (s *Store) Search(ctx context.Context, account, root, term string) ([]Entry, error) {
	term = strings.TrimSpace(term)
	if term == "" {
		return s.List(ctx, account, root)
	}
	if len(term) > 512 {
		return nil, fs.ErrInvalid
	}
	root, err := Clean(root)
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimSuffix(root, "/") + "/"
	rows, err := s.db.QueryContext(ctx, `SELECT path,mode,coalesce(size,0),modified_at FROM files LEFT JOIN blobs USING(digest)
	WHERE account_id=? AND substr(path,1,length(?))=? AND instr(lower(substr(path,length(?)+1)),lower(?))>0
	ORDER BY modified_at DESC,path LIMIT 500`, account, prefix, prefix, prefix, term)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Entry
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, entry)
	}
	return result, rows.Err()
}
