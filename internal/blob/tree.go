package blob

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

const (
	MaxTreeBytes   = 128 << 20
	MaxTreeEntries = 10000
)

var (
	ErrTreeLimit       = errors.New("tree exceeds the entry or size limit")
	ErrVersionConflict = errors.New("tree has changed")
)

type TreeFile struct {
	Path string
	Mode fs.FileMode
	Body []byte
}

type Tree struct {
	Version string
	Files   []TreeFile
}

type TreeUpdate struct {
	Root     string
	Files    []TreeFile
	Expected string
}

type treeEntry struct {
	TreeFile
	digest   sql.NullString
	size     int64
	checksum uint32
	modified int64
}

func (s *ScopedStore) readTreeEntries(ctx context.Context, tx *sql.Tx, account, root string, limit int) ([]treeEntry, error) {
	rows, err := tx.QueryContext(ctx, `SELECT path,mode,digest,coalesce(size,0),coalesce(checksum,0),modified_at
	FROM active_files LEFT JOIN blobs USING(digest) WHERE account_id=? AND kind=? AND `+subtree+" ORDER BY path LIMIT ?",
		append(append([]any{account, s.kind}, treeArgs(root)...), limit+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []treeEntry
	for rows.Next() {
		if len(entries) >= limit {
			return nil, ErrTreeLimit
		}
		var item treeEntry
		if err := rows.Scan(&item.Path, &item.Mode, &item.digest, &item.size, &item.checksum, &item.modified); err != nil {
			return nil, err
		}
		item.Path = strings.TrimPrefix(item.Path, root)
		if item.Path == "" {
			item.Path = "/"
		}
		entries = append(entries, item)
	}
	return entries, rows.Err()
}

func versionFor(entries []treeEntry) string {
	if len(entries) == 0 {
		return ""
	}
	hash := sha256.New()
	for _, item := range entries {
		_, _ = fmt.Fprintf(hash, "%q\x00%s\x00%d\x00%d\n", item.Path, item.digest.String, item.Mode, item.modified)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (s *ScopedStore) treeRoots(roots []string) ([]string, error) {
	if len(roots) > MaxTreeEntries {
		return nil, ErrTreeLimit
	}
	clean := make([]string, 0, len(roots))
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		name, err := s.mutableTree(root)
		if err != nil {
			return nil, err
		}
		if name != root || seen[name] {
			return nil, fs.ErrInvalid
		}
		seen[name] = true
		clean = append(clean, name)
	}
	return clean, nil
}

func (s *ScopedStore) TreeVersions(ctx context.Context, account string, roots []string) (map[string]string, error) {
	roots, err := s.treeRoots(roots)
	if err != nil {
		return nil, err
	}
	versions := make(map[string]string, len(roots))
	err = s.db.Transaction(ctx, func(tx *sql.Tx) error {
		remaining := MaxTreeEntries
		for _, root := range roots {
			entries, err := s.readTreeEntries(ctx, tx, account, root, remaining)
			if err != nil {
				return err
			}
			remaining -= len(entries)
			versions[root] = versionFor(entries)
		}
		return nil
	})
	return versions, err
}

func (s *ScopedStore) ReadTree(ctx context.Context, account, root string) (Tree, error) {
	trees, err := s.ReadTrees(ctx, account, []string{root})
	return trees[root], err
}

func (s *ScopedStore) ReadTrees(ctx context.Context, account string, roots []string) (map[string]Tree, error) {
	roots, err := s.treeRoots(roots)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshots := make(map[string][]treeEntry, len(roots))
	err = s.db.Transaction(ctx, func(tx *sql.Tx) error {
		remainingBytes, remainingEntries := int64(MaxTreeBytes), MaxTreeEntries
		for _, root := range roots {
			entries, err := s.readTreeEntries(ctx, tx, account, root, remainingEntries)
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				return fs.ErrNotExist
			}
			remainingEntries -= len(entries)
			for _, entry := range entries {
				if entry.size > remainingBytes {
					return ErrTreeLimit
				}
				remainingBytes -= entry.size
			}
			snapshots[root] = entries
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The metadata is a snapshot, and the lock keeps GC from removing its
	// immutable objects while they are being read.
	trees := make(map[string]Tree, len(roots))
	for _, root := range roots {
		entries := snapshots[root]
		tree := Tree{Version: versionFor(entries), Files: make([]TreeFile, 0, len(entries))}
		for _, entry := range entries {
			if entry.digest.Valid {
				body, err := s.readFileBlob(ctx, path.Join(root, entry.Path), entry.digest.String, entry.size, entry.checksum)
				if err != nil {
					return nil, err
				}
				entry.Body = body
			}
			tree.Files = append(tree.Files, entry.TreeFile)
		}
		trees[root] = tree
	}
	return trees, nil
}

func (s *ScopedStore) prepareTree(update TreeUpdate, remaining *int, remainingBytes *int64) ([]treeEntry, error) {
	files := make(map[string]TreeFile, len(update.Files))
	for _, file := range update.Files {
		clean, err := Clean(file.Path)
		if err != nil || clean != file.Path || len(path.Join(update.Root, file.Path)) > 4096 {
			return nil, fs.ErrInvalid
		}
		if _, exists := files[clean]; exists {
			return nil, fs.ErrInvalid
		}
		name := path.Join(update.Root, file.Path)
		if s.kind == Index && !validIndexPath(name) {
			return nil, fs.ErrInvalid
		}
		if *remaining == 0 {
			return nil, ErrTreeLimit
		}
		(*remaining)--
		switch file.Mode.Type() {
		case fs.ModeDir:
			if len(file.Body) != 0 {
				return nil, fs.ErrInvalid
			}
			file.Mode = fs.ModeDir | file.Mode.Perm()
		case 0:
			if clean == "/" {
				return nil, fs.ErrInvalid
			}
			size := int64(len(file.Body))
			if size > s.maxFile || size > *remainingBytes {
				return nil, ErrTreeLimit
			}
			if s.kind == Index {
				if err := s.validateIndexDocument(name, file.Body); err != nil {
					return nil, err
				}
			}
			*remainingBytes -= size
			file.Mode = file.Mode.Perm()
		default:
			return nil, fs.ErrInvalid
		}
		files[clean] = file
	}
	ensureDir := func(name string) error {
		if file, ok := files[name]; ok {
			if !file.Mode.IsDir() {
				return fs.ErrInvalid
			}
			return nil
		}
		if *remaining == 0 {
			return ErrTreeLimit
		}
		(*remaining)--
		files[name] = TreeFile{Path: name, Mode: fs.ModeDir | 0755}
		return nil
	}
	for _, file := range update.Files {
		for dir := path.Dir(file.Path); ; dir = path.Dir(dir) {
			if err := ensureDir(dir); err != nil {
				return nil, err
			}
			if dir == "/" {
				break
			}
		}
	}
	if err := ensureDir("/"); err != nil {
		return nil, err
	}
	entries := make([]treeEntry, 0, len(files))
	for _, file := range files {
		entries = append(entries, treeEntry{TreeFile: file, size: int64(len(file.Body))})
	}
	slices.SortFunc(entries, func(a, b treeEntry) int { return strings.Compare(a.Path, b.Path) })
	return entries, nil
}

func (s *ScopedStore) ReplaceTree(ctx context.Context, account, root string, files []TreeFile, expected string) (string, error) {
	versions, err := s.replaceTrees(ctx, account, []TreeUpdate{{Root: root, Files: files, Expected: expected}})
	return versions[root], err
}

func (s *ScopedStore) ReplaceTrees(ctx context.Context, account string, updates []TreeUpdate) error {
	_, err := s.replaceTrees(ctx, account, updates)
	return err
}

func (s *ScopedStore) replaceTrees(ctx context.Context, account string, updates []TreeUpdate) (map[string]string, error) {
	if len(updates) > MaxTreeEntries {
		return nil, ErrTreeLimit
	}
	roots := make([]string, 0, len(updates))
	for _, update := range updates {
		roots = append(roots, update.Root)
	}
	if _, err := s.treeRoots(roots); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		seen[root] = true
	}
	for _, root := range roots {
		for parent := path.Dir(root); parent != "/"; parent = path.Dir(parent) {
			if seen[parent] {
				return nil, fs.ErrInvalid
			}
		}
	}
	remaining, remainingBytes := MaxTreeEntries, int64(MaxTreeBytes)
	prepared := make([][]treeEntry, len(updates))
	for i, update := range updates {
		entries, err := s.prepareTree(update, &remaining, &remainingBytes)
		if err != nil {
			return nil, err
		}
		prepared[i] = entries
	}
	total := MaxTreeBytes - remainingBytes
	s.mu.Lock()
	defer s.mu.Unlock()
	// Avoid writing objects for known stale requests or over-quota uploads.
	if err := s.db.Transaction(ctx, func(tx *sql.Tx) error {
		return s.checkUpdates(ctx, tx, account, updates, total)
	}); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	for _, entries := range prepared {
		for i := range entries {
			entry := &entries[i]
			entry.modified = now
			if !entry.Mode.IsDir() {
				key, err := s.putBlob(ctx, entry.Body, now)
				if err != nil {
					return nil, err
				}
				entry.digest = sql.NullString{String: key, Valid: true}
			}
		}
	}
	versions := make(map[string]string, len(updates))
	err := s.db.Transaction(ctx, func(tx *sql.Tx) error {
		if err := s.checkUpdates(ctx, tx, account, updates, total); err != nil {
			return err
		}
		for i, update := range updates {
			if err := s.makeDirs(ctx, tx, account, path.Dir(update.Root), 0755); err != nil {
				return err
			}
			where, args := s.filter(account, treeArgs(update.Root)...)
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+s.table()+" WHERE "+where+" AND "+subtree, args...); err != nil {
				return err
			}
			for _, entry := range prepared[i] {
				name := path.Join(update.Root, entry.Path)
				if s.kind == Index && entry.digest.Valid {
					if err := putIndexDocument(ctx, tx, entry.digest.String, entry.Body); err != nil {
						return err
					}
				}
				if _, err := s.insert(ctx, tx, account, name, entry.digest, entry.Mode, entry.modified, ""); err != nil {
					return err
				}
			}
			versions[update.Root] = versionFor(prepared[i])
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return versions, nil
}

func (s *ScopedStore) checkUpdates(ctx context.Context, tx *sql.Tx, account string, updates []TreeUpdate, total int64) error {
	remaining := MaxTreeEntries
	for _, update := range updates {
		entries, err := s.readTreeEntries(ctx, tx, account, update.Root, remaining)
		if err != nil {
			return err
		}
		if versionFor(entries) != update.Expected {
			return ErrVersionConflict
		}
		remaining -= len(entries)
		for _, entry := range entries {
			total -= entry.size
		}
	}
	return s.checkQuota(ctx, tx, account, total, time.Now().UnixMilli())
}
