package blob

import (
	"bytes"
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
	"unicode/utf8"

	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
)

type Scope string

const (
	Space               Scope = ""
	Instructions        Scope = "instructions"
	LegacyInstructions  Scope = "legacy_instructions"
	Skills              Scope = "skills"
	Stickers            Scope = "stickers"
	Index               Scope = "index"
	Memory              Scope = "memory"
	ProjectInstructions Scope = "project_instructions"

	InstructionsPath = "/AGENTS.md"
	MemoryPath       = "/MEMORY.md"
	defaultRetention = 7 * 24 * time.Hour
)

var ErrQuota = errors.New("account storage quota exceeded")

type Store struct {
	*ScopedStore
}

type ScopedStore struct {
	*storage
	kind Scope
}

type storage struct {
	db        *db.Store
	backend   backend
	mu        sync.Mutex
	maxFile   int64
	quota     int64
	retention time.Duration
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
	retention := cfg.TrashRetention
	if retention == 0 {
		retention = defaultRetention
	}
	data := &storage{db: database.For(db.Files), backend: backend, maxFile: cfg.MaxFileBytes, quota: cfg.QuotaStorageBytes, retention: retention}
	if err := data.migrateProjectInstructions(ctx, database.For(db.Conversations)); err != nil {
		return nil, err
	}
	return &Store{ScopedStore: &ScopedStore{storage: data, kind: Space}}, nil
}

func (s *Store) Scope(kind Scope) *ScopedStore {
	return &ScopedStore{storage: s.storage, kind: kind}
}

func (s *storage) MaxFileBytes() int64 { return s.maxFile }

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

func (s *ScopedStore) clean(name string) (string, error) {
	name, err := Clean(name)
	if err != nil {
		return "", err
	}
	switch s.kind {
	case Space, Skills, Stickers:
		return name, nil
	case Index:
		if !validIndexPath(name) {
			return "", fs.ErrInvalid
		}
		return name, nil
	case Instructions, LegacyInstructions:
		if name == "/" || name == InstructionsPath {
			return name, nil
		}
	case Memory:
		if name == "/" || name == MemoryPath {
			return name, nil
		}
	case ProjectInstructions:
		if name == "/" || validProjectInstructionsFile(name) {
			return name, nil
		}
	}
	return "", fs.ErrPermission
}

func (s *ScopedStore) mutableTree(name string) (string, error) {
	name, err := s.clean(name)
	if err != nil {
		return "", err
	}
	if name == "/" || s.kind.virtualTextFile() || s.kind == LegacyInstructions {
		return "", fs.ErrPermission
	}
	return name, nil
}

type rowReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const columns = "path, mode, coalesce(size,0), modified_at"
const subtree = "(path=? OR (path>=? AND path<?))"

func treeArgs(name string) []any { return []any{name, name + "/", name + "0"} }

func (s *ScopedStore) Stat(ctx context.Context, account, name string) (Entry, error) {
	name, err := s.clean(name)
	if err != nil {
		return Entry{}, err
	}
	return s.stat(ctx, s.db, account, name)
}

func (s *ScopedStore) stat(ctx context.Context, q rowReader, account, name string) (Entry, error) {
	if name == "/" {
		return Entry{Path: "/", Mode: fs.ModeDir | 0755}, nil
	}
	entry, err := scanEntry(q.QueryRowContext(ctx, "SELECT "+columns+" FROM active_files LEFT JOIN blobs USING(digest) WHERE account_id=? AND kind=? AND path=?", account, s.kind, name))
	if errors.Is(err, fs.ErrNotExist) && s.kind.virtualTextFile() {
		return Entry{Path: name, Mode: 0600, Modified: time.UnixMilli(0)}, nil
	}
	return entry, err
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

func (s *ScopedStore) List(ctx context.Context, account, name string) ([]Entry, error) {
	info, err := s.Stat(ctx, account, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode.IsDir() {
		return nil, fs.ErrInvalid
	}
	if s.kind == Instructions || s.kind == LegacyInstructions {
		entry, err := s.Stat(ctx, account, InstructionsPath)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return []Entry{entry}, nil
	}
	if s.kind == Memory {
		entry, err := s.Stat(ctx, account, MemoryPath)
		return []Entry{entry}, err
	}
	prefix := strings.TrimSuffix(info.Path, "/") + "/"
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+` FROM active_files
	LEFT JOIN blobs USING(digest) WHERE account_id=? AND kind=? AND substr(path,1,length(?))=?
	AND instr(substr(path,length(?)+1),'/')=0 ORDER BY path LIMIT 10001`, account, s.kind, prefix, prefix, prefix)
	return collectEntries(rows, err, 10000)
}

func collectEntries(rows *sql.Rows, err error, limit int) ([]Entry, error) {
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
		if len(entries) == limit {
			return nil, fmt.Errorf("directory entry limit exceeded")
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (s *ScopedStore) Read(ctx context.Context, account, name string) ([]byte, error) {
	body, _, err := s.ReadVersion(ctx, account, name)
	return body, err
}

func (s *ScopedStore) ReadVersion(ctx context.Context, account, name string) ([]byte, string, error) {
	return s.ReadChanged(ctx, account, name, "")
}

var emptyDigest = fmt.Sprintf("%x", sha256.Sum256(nil))

func (s *ScopedStore) Revision(ctx context.Context, account, name string) (string, error) {
	name, err := s.clean(name)
	if err != nil {
		return "", err
	}
	var digest string
	err = s.db.QueryRowContext(ctx, `SELECT digest FROM active_files
		WHERE account_id=? AND kind=? AND path=? AND digest IS NOT NULL`, account, s.kind, name).Scan(&digest)
	if errors.Is(err, sql.ErrNoRows) {
		if s.kind.virtualTextFile() && name != "/" {
			return emptyDigest, nil
		}
		return "", fs.ErrNotExist
	}
	return digest, err
}

// ReadChanged returns a nil body when the supplied content digest is current.
func (s *ScopedStore) ReadChanged(ctx context.Context, account, name, previousDigest string) ([]byte, string, error) {
	name, err := s.clean(name)
	if err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var key string
	var size int64
	var checksum uint32
	err = s.db.QueryRowContext(ctx, `SELECT digest,size,checksum FROM active_files JOIN blobs USING(digest)
	WHERE account_id=? AND kind=? AND path=?`, account, s.kind, name).Scan(&key, &size, &checksum)
	if errors.Is(err, sql.ErrNoRows) {
		if s.kind.virtualTextFile() && name != "/" {
			if previousDigest == emptyDigest {
				return nil, emptyDigest, nil
			}
			return []byte{}, emptyDigest, nil
		}
		return nil, "", fs.ErrNotExist
	}
	if err != nil {
		return nil, "", err
	}
	if previousDigest == key {
		return nil, key, nil
	}
	body, err := s.readFileBlob(ctx, name, key, size, checksum)
	return body, key, err
}

func (s *storage) readFileBlob(ctx context.Context, name, key string, size int64, checksum uint32) ([]byte, error) {
	body, err := s.readVerified(ctx, key, size, checksum)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("stored content missing for %q", name)
	}
	return body, err
}

func (s *storage) readVerified(ctx context.Context, key string, size int64, checksum uint32) ([]byte, error) {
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

func (s *storage) putBlob(ctx context.Context, body []byte, now int64) (string, error) {
	hash := sha256.Sum256(body)
	key := hex.EncodeToString(hash[:])
	checksum, size := crc32.ChecksumIEEE(body), int64(len(body))
	// A failed write leaves its unreferenced candidate eligible for cleanup.
	_, err := s.db.ExecContext(ctx, `INSERT INTO blobs VALUES(?,?,?,?)
	ON CONFLICT(digest) DO UPDATE SET touched_at=excluded.touched_at`, key, checksum, size, now)
	if err != nil {
		return "", err
	}
	if _, err := s.readVerified(ctx, key, size, checksum); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if err := s.backend.put(ctx, key, body); err != nil {
			return "", err
		}
		if _, err := s.readVerified(ctx, key, size, checksum); err != nil {
			return "", err
		}
	}
	return key, nil
}

func (s *ScopedStore) table() string {
	if s.kind == Space {
		return "files"
	}
	return "special_files"
}

func (s *ScopedStore) filter(account string, extra ...any) (string, []any) {
	if s.kind == Space {
		return "account_id=?", append([]any{account}, extra...)
	}
	return "account_id=? AND kind=?", append([]any{account, s.kind}, extra...)
}

func (s *ScopedStore) insert(ctx context.Context, tx *sql.Tx, account, name string, digest any, mode fs.FileMode, now int64, update string) (sql.Result, error) {
	if s.kind == Space {
		return tx.ExecContext(ctx, "INSERT INTO files (account_id,path,digest,mode,modified_at) VALUES(?,?,?,?,?)"+update, account, name, digest, mode, now)
	}
	return tx.ExecContext(ctx, "INSERT INTO special_files (account_id,kind,path,digest,mode,modified_at) VALUES(?,?,?,?,?,?)"+update, account, s.kind, name, digest, mode, now)
}

func (s *ScopedStore) Write(ctx context.Context, account, name string, body []byte, mode fs.FileMode, parents, overwrite bool) error {
	return s.write(ctx, account, name, body, mode, parents, overwrite, "")
}

func (s *ScopedStore) WriteIfMatch(ctx context.Context, account, name string, body []byte, mode fs.FileMode, parents bool, revision string) error {
	if revision == "" {
		return fs.ErrInvalid
	}
	return s.write(ctx, account, name, body, mode, parents, true, revision)
}

func (s *ScopedStore) write(ctx context.Context, account, name string, body []byte, mode fs.FileMode, parents, overwrite bool, revision string) error {
	name, err := s.clean(name)
	if err != nil {
		return err
	}
	if name == "/" || s.kind == LegacyInstructions {
		return fs.ErrPermission
	}
	if int64(len(body)) > s.maxFile {
		return fs.ErrInvalid
	}
	if s.kind.virtualTextFile() {
		if !overwrite {
			return fs.ErrExist
		}
		if !utf8.Valid(body) || bytes.IndexByte(body, 0) != -1 {
			return fs.ErrInvalid
		}
		mode = 0600
	}
	if s.kind == Index {
		if err := s.validateIndexDocument(name, body); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UnixMilli()
	key, err := s.putBlob(ctx, body, now)
	if err != nil {
		return err
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if s.kind != ProjectInstructions {
			if parents {
				if err := s.makeDirs(ctx, tx, account, path.Dir(name), 0755); err != nil {
					return err
				}
			} else if err := s.isDirectory(ctx, tx, account, path.Dir(name)); err != nil {
				return err
			}
		}
		var previous int64
		var oldMode fs.FileMode
		var dig string
		err := tx.QueryRowContext(ctx, `SELECT coalesce(size,0),mode,coalesce(digest,'') FROM active_files
		LEFT JOIN blobs USING(digest) WHERE account_id=? AND kind=? AND path=?`, account, s.kind, name).Scan(&previous, &oldMode, &dig)
		existing := err == nil
		switch {
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return err
		case !existing && s.kind.virtualTextFile():
			dig = emptyDigest
		}
		if revision != "" && revision != dig {
			return ErrVersionConflict
		}
		if existing && (!overwrite || oldMode.IsDir()) {
			return fs.ErrExist
		}
		if err := s.checkQuota(ctx, tx, account, int64(len(body))-previous, time.Now().UnixMilli()); err != nil {
			return err
		}
		if existing && s.kind.virtualTextFile() {
			mode = oldMode
		}
		if s.kind == Index {
			if err := putIndexDocument(ctx, tx, key, body); err != nil {
				return err
			}
		}
		_, err = s.insert(ctx, tx, account, name, key, mode.Perm(), now,
			" ON CONFLICT DO UPDATE SET digest=excluded.digest,mode=excluded.mode,modified_at=excluded.modified_at")
		return err
	})
}

func (s *ScopedStore) isDirectory(ctx context.Context, tx *sql.Tx, account, name string) error {
	entry, err := s.stat(ctx, tx, account, name)
	if err != nil {
		return err
	}
	if !entry.Mode.IsDir() {
		return fs.ErrInvalid
	}
	return nil
}

func (s *ScopedStore) makeDirs(ctx context.Context, tx *sql.Tx, account, name string, mode fs.FileMode) error {
	if name == "/" {
		return nil
	}
	if err := s.makeDirs(ctx, tx, account, path.Dir(name), mode); err != nil {
		return err
	}
	if _, err := s.insert(ctx, tx, account, name, nil, fs.ModeDir|mode.Perm(), time.Now().UnixMilli(), " ON CONFLICT DO NOTHING"); err != nil {
		return err
	}
	return s.isDirectory(ctx, tx, account, name)
}

func (s *ScopedStore) Mkdir(ctx context.Context, account, name string, mode fs.FileMode, parents bool) error {
	name, err := s.clean(name)
	if err != nil {
		return err
	}
	if s.kind.virtualTextFile() || s.kind == LegacyInstructions || name == "/" && s.kind != Space {
		return fs.ErrPermission
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if parents {
			return s.makeDirs(ctx, tx, account, name, mode)
		}
		if name == "/" {
			return fs.ErrExist
		}
		if err := s.isDirectory(ctx, tx, account, path.Dir(name)); err != nil {
			return err
		}
		result, err := s.insert(ctx, tx, account, name, nil, fs.ModeDir|mode.Perm(), time.Now().UnixMilli(), " ON CONFLICT DO NOTHING")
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

func (s *ScopedStore) Rename(ctx context.Context, account, oldName, newName string) error {
	oldName, err := s.mutableTree(oldName)
	if err != nil {
		return err
	}
	newName, err = s.mutableTree(newName)
	if err != nil {
		return err
	}
	if strings.HasPrefix(newName, oldName+"/") {
		return fs.ErrInvalid
	}
	if oldName == newName {
		_, err := s.Stat(ctx, account, oldName)
		return err
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if err := s.isDirectory(ctx, tx, account, path.Dir(newName)); err != nil {
			return err
		}
		if err := s.checkMissing(ctx, tx, account, newName); err != nil {
			return err
		}
		return s.renameTree(ctx, tx, account, oldName, newName)
	})
}

// RenameReplacing moves a tree and applies the scope's removal policy to an
// existing target in the same transaction.
func (s *ScopedStore) RenameReplacing(ctx context.Context, account, from, to string) error {
	from, err := s.mutableTree(from)
	if err != nil {
		return err
	}
	to, err = s.mutableTree(to)
	if err != nil {
		return err
	}
	if strings.HasPrefix(to, from+"/") || strings.HasPrefix(from, to+"/") {
		return fs.ErrInvalid
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		source, err := s.stat(ctx, tx, account, from)
		if err != nil || from == to {
			return err
		}
		if err := s.isDirectory(ctx, tx, account, path.Dir(to)); err != nil {
			return err
		}
		target, err := s.stat(ctx, tx, account, to)
		switch {
		case err == nil:
			if source.Mode.IsDir() != target.Mode.IsDir() {
				return fs.ErrInvalid
			}
			if err := s.removeTree(ctx, tx, account, target); err != nil {
				return err
			}
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
		return s.renameTree(ctx, tx, account, from, to)
	})
}

func (s *ScopedStore) renameTree(ctx context.Context, tx *sql.Tx, account, from, to string) error {
	if s.kind == Index {
		if err := s.validateIndexDestination(ctx, tx, account, from, to); err != nil {
			return err
		}
	}
	where, args := s.filter(account, treeArgs(from)...)
	result, err := tx.ExecContext(ctx, "UPDATE "+s.table()+" SET path=? || substr(path,length(?)+1) WHERE "+where+" AND "+subtree,
		append([]any{to, from}, args...)...)
	return affected(result, err, fs.ErrNotExist)
}

func (s *ScopedStore) checkMissing(ctx context.Context, tx *sql.Tx, account, name string) error {
	_, err := s.stat(ctx, tx, account, name)
	switch {
	case err == nil:
		return fs.ErrExist
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

func (s *ScopedStore) SetMetadata(ctx context.Context, account, name string, mode *fs.FileMode, modified *time.Time) error {
	name, err := s.mutableTree(name)
	if err != nil {
		return err
	}
	var mask, timestamp any
	if mode != nil {
		mask = mode.Perm()
	}
	if modified != nil {
		timestamp = modified.UnixMilli()
	}
	where, args := s.filter(account, name)
	result, err := s.db.ExecContext(ctx, "UPDATE "+s.table()+` SET mode=coalesce((mode & ~511)|?,mode),
	modified_at=coalesce(?,modified_at) WHERE `+where+" AND path=?", append([]any{mask, timestamp}, args...)...)
	return affected(result, err, fs.ErrNotExist)
}

func (s *ScopedStore) Copy(ctx context.Context, account, from, to string) error {
	from, err := s.mutableTree(from)
	if err != nil {
		return err
	}
	to, err = s.mutableTree(to)
	if err != nil {
		return err
	}
	if from == to || strings.HasPrefix(to, from+"/") {
		return fs.ErrInvalid
	}
	return s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if err := s.isDirectory(ctx, tx, account, path.Dir(to)); err != nil {
			return err
		}
		if err := s.checkMissing(ctx, tx, account, to); err != nil {
			return err
		}
		if s.kind == Index {
			if err := s.validateIndexDestination(ctx, tx, account, from, to); err != nil {
				return err
			}
		}
		now := time.Now().UnixMilli()
		if s.quota > 0 {
			extra, err := s.treeSize(ctx, tx, account, from)
			if err != nil {
				return err
			}
			if err := s.checkQuota(ctx, tx, account, extra, now); err != nil {
				return err
			}
		}
		where, args := s.filter(account, treeArgs(from)...)
		fields := "account_id"
		if s.kind != Space {
			fields += ",kind"
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO "+s.table()+"("+fields+",path,digest,mode,modified_at) SELECT "+
			fields+",? || substr(path,length(?)+1),digest,mode,? FROM "+s.table()+" WHERE "+where+" AND "+subtree,
			append([]any{to, from, now}, args...)...)
		return affected(result, err, fs.ErrNotExist)
	})
}

func (s *ScopedStore) treeSize(ctx context.Context, tx *sql.Tx, account, root string) (int64, error) {
	var size int64
	err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(size),0) FROM active_files JOIN blobs USING(digest)
	WHERE account_id=? AND kind=? AND `+subtree, append([]any{account, s.kind}, treeArgs(root)...)...).Scan(&size)
	return size, err
}

func (s *ScopedStore) Search(ctx context.Context, account, root, term string) ([]Entry, error) {
	term = strings.TrimSpace(term)
	if term == "" {
		return s.List(ctx, account, root)
	}
	if len(term) > 512 {
		return nil, fs.ErrInvalid
	}
	root, err := s.clean(root)
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimSuffix(root, "/") + "/"
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+` FROM active_files LEFT JOIN blobs USING(digest)
	WHERE account_id=? AND kind=? AND substr(path,1,length(?))=? AND instr(lower(substr(path,length(?)+1)),lower(?))>0
	ORDER BY modified_at DESC,path LIMIT 500`, account, s.kind, prefix, prefix, prefix, term)
	return collectEntries(rows, err, 500)
}

func (s *Store) Usage(ctx context.Context, account string) (int64, error) {
	return storageUsage(ctx, s.db, account, time.Now().UnixMilli())
}

func storageUsage(ctx context.Context, q rowReader, account string, now int64) (int64, error) {
	return storageUsageIn(ctx, q, "", account, now)
}

func storageUsageIn(ctx context.Context, q rowReader, schema, account string, now int64) (int64, error) {
	var size int64
	err := q.QueryRowContext(ctx, "SELECT coalesce(sum(size),0) FROM "+schema+"storage_refs JOIN "+schema+`blobs USING(digest)
	WHERE account_id=? AND (expires_at IS NULL OR expires_at>?)`, account, now).Scan(&size)
	return size, err
}

func (s *storage) checkQuota(ctx context.Context, q rowReader, account string, delta, now int64) error {
	if s.quota == 0 || delta <= 0 {
		return nil
	}
	used, err := storageUsage(ctx, q, account, now)
	if err != nil {
		return err
	}
	if delta > s.quota-used {
		return ErrQuota
	}
	return nil
}
