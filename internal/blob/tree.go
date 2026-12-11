package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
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
	Path   string
	Mode   fs.FileMode
	Body   []byte
	Source *StagedContent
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
	digest   *string
	size     int64
	checksum uint32
	modified int64
}

func (s *ScopedStore) readTreeEntries(ctx context.Context, client *ent.Client, account, root string, limit int) ([]treeEntry, error) {
	files, err := s.listFiles(ctx, client, account, pathTree(root), limit+1, ent.Asc(file.FieldPath))
	if err != nil {
		return nil, err
	}
	if len(files) > limit {
		return nil, ErrTreeLimit
	}
	return treeEntriesFor(root, files), nil
}

func treeEntriesFor(root string, files []fileEntry) []treeEntry {
	entries := make([]treeEntry, 0, len(files))
	for _, entry := range files {
		name := strings.TrimPrefix(entry.Path, root)
		if name == "" {
			name = "/"
		}
		entries = append(entries, treeEntry{
			TreeFile: TreeFile{Path: name, Mode: entry.Mode}, digest: entry.digest, size: entry.Size,
			checksum: entry.checksum, modified: entry.Modified.UnixMilli(),
		})
	}
	return entries
}

func versionFor(entries []treeEntry) string {
	if len(entries) == 0 {
		return ""
	}
	hash := sha256.New()
	for _, item := range entries {
		var digest string
		if item.digest != nil {
			digest = *item.digest
		}
		_, _ = fmt.Fprintf(hash, "%q\x00%s\x00%d\x00%d\n", item.Path, digest, item.Mode, item.modified)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (s *ScopedStore) treeRoots(roots []string) ([]string, error) {
	if s.kind == Index {
		return nil, fs.ErrPermission
	}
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
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		remaining := MaxTreeEntries
		for _, root := range roots {
			entries, err := s.readTreeEntries(ctx, tx.Client(), account, root, remaining)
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshots, err := s.treeSnapshot(ctx, account, roots)
	if err != nil {
		return nil, err
	}
	trees := make(map[string]Tree, len(roots))
	for _, root := range roots {
		entries := snapshots[root]
		tree := Tree{Version: versionFor(entries), Files: make([]TreeFile, 0, len(entries))}
		for _, entry := range entries {
			if entry.digest != nil {
				body, err := s.readFileBlob(ctx, path.Join(root, entry.Path), *entry.digest, entry.size, entry.checksum)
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

func (s *ScopedStore) treeSnapshot(ctx context.Context, account string, roots []string) (map[string][]treeEntry, error) {
	snapshots := make(map[string][]treeEntry, len(roots))
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		remainingBytes, remainingEntries := int64(MaxTreeBytes), MaxTreeEntries
		for _, root := range roots {
			entries, err := s.readTreeEntries(ctx, tx.Client(), account, root, remainingEntries)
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
	return snapshots, err
}

func TreeContentRevision(versions map[string]string) string {
	hash := sha256.New()
	for _, root := range slices.Sorted(maps.Keys(versions)) {
		_, _ = fmt.Fprintf(hash, "%q\x00%s\n", root, versions[root])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func treeFileSize(file TreeFile) int64 {
	if file.Source != nil {
		return file.Source.Size
	}
	return int64(len(file.Body))
}

func (s *ScopedStore) prepareTree(ctx context.Context, update TreeUpdate, remaining *int, remainingBytes *int64) ([]treeEntry, error) {
	if err := s.kind.validatePackPath(update.Root, true); err != nil {
		return nil, err
	}
	files := make(map[string]TreeFile, len(update.Files))
	for _, file := range update.Files {
		clean, err := Clean(file.Path)
		physical := path.Join(update.Root, file.Path)
		if err != nil || clean != file.Path || len(physical) > 4096 {
			return nil, fs.ErrInvalid
		}
		if err := s.kind.validatePackPath(physical, file.Mode.IsDir()); err != nil {
			return nil, err
		}
		if _, exists := files[clean]; exists {
			return nil, fs.ErrInvalid
		}
		if *remaining == 0 {
			return nil, ErrTreeLimit
		}
		(*remaining)--
		switch file.Mode.Type() {
		case fs.ModeDir:
			if len(file.Body) != 0 || file.Source != nil {
				return nil, fs.ErrInvalid
			}
			file.Mode = fs.ModeDir | file.Mode.Perm()
		case 0:
			if clean == "/" {
				return nil, fs.ErrInvalid
			}
			size := treeFileSize(file)
			if file.Source != nil && (len(file.Body) != 0 || !s.kind.isPack()) {
				return nil, fs.ErrInvalid
			}
			if size > s.MaxFileBytes() || size > *remainingBytes {
				return nil, ErrTreeLimit
			}
			if s.kind == StickerPacks {
				if err := validateStickerTreeFile(file); err != nil {
					return nil, err
				}
			}
			if s.kind == SkillPacks && packSkillManifest(physical) {
				if err := validateSkillTreeFile(ctx, file); err != nil {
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
		entries = append(entries, treeEntry{TreeFile: file, size: treeFileSize(file)})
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
		if s.kind.isPack() && path.Dir(root) == "/" {
			return nil, fs.ErrPermission
		}
		for parent := path.Dir(root); parent != "/"; parent = path.Dir(parent) {
			if seen[parent] {
				return nil, fs.ErrInvalid
			}
		}
	}
	remaining, remainingBytes := MaxTreeEntries, int64(MaxTreeBytes)
	prepared := make([][]treeEntry, len(updates))
	for i, update := range updates {
		entries, err := s.prepareTree(ctx, update, &remaining, &remainingBytes)
		if err != nil {
			return nil, err
		}
		prepared[i] = entries
	}
	total := MaxTreeBytes - remainingBytes
	versions := make(map[string]string, len(updates))
	ctx = capturePackHistory(ctx, s.kind, "import")
	err := s.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error {
		for _, root := range roots {
			if err := s.requirePackRoot(ctx, tx.Client(), account, root); err != nil {
				return err
			}
		}
		previous, err := s.checkUpdates(ctx, tx.Client(), account, updates, total)
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		for i, update := range updates {
			if err := s.makeDirs(ctx, tx, account, path.Dir(update.Root), 0755); err != nil {
				return err
			}
			prior, err := s.subtreeFiles(ctx, tx.Client(), account, update.Root)
			if err != nil {
				return err
			}
			previousByPath := make(map[string]fileEntry, len(prior))
			for _, entry := range prior {
				previousByPath[entry.Path] = entry
			}
			if err := s.deleteTree(ctx, tx, account, update.Root); err != nil {
				return err
			}
			entries := make([]fileEntry, 0, len(prepared[i]))
			for j := range prepared[i] {
				entry := &prepared[i][j]
				entry.modified = now
				var searchable string
				if !entry.Mode.IsDir() {
					var key string
					var err error
					if entry.Source != nil {
						source := entry.Source.source()
						searchable, err = contentSearchText(source, nil)
						if err == nil {
							key, err = s.putBlobSource(ctx, tx, source, now, uploads)
						}
					} else {
						searchable = searchableBytes(entry.Body)
						key, err = s.putBlob(ctx, tx, entry.Body, now, uploads)
					}
					if err != nil {
						return err
					}
					entry.digest = &key
				}
				name := path.Join(update.Root, entry.Path)
				previous := previousByPath[name]
				entries = append(entries, fileEntry{Entry: Entry{ID: previous.ID, Path: name, Mode: entry.Mode, Modified: time.UnixMilli(now),
					Meta: previous.Meta, MetaRevision: previous.MetaRevision}, digest: entry.digest, text: searchable,
					id: previous.id, libraryParentID: previous.libraryParentID, createdAt: previous.createdAt, librarySource: previous.librarySource, restore: previous.Mode.IsDir() == entry.Mode.IsDir()})
			}
			if err := s.createFiles(ctx, tx, account, entries); err != nil {
				return err
			}
			versions[update.Root] = versionFor(prepared[i])
		}
		return s.releaseBlobs(ctx, tx, previous, now)
	})
	if err != nil {
		return nil, err
	}
	return versions, nil
}

func (s *ScopedStore) checkUpdates(ctx context.Context, client *ent.Client, account string, updates []TreeUpdate, total int64) ([]string, error) {
	var previous []string
	remaining := MaxTreeEntries
	for _, update := range updates {
		entries, err := s.readTreeEntries(ctx, client, account, update.Root, remaining)
		if err != nil {
			return nil, err
		}
		if versionFor(entries) != update.Expected {
			return nil, ErrVersionConflict
		}
		remaining -= len(entries)
		for _, entry := range entries {
			total -= entry.size
			if entry.digest != nil {
				previous = append(previous, *entry.digest)
			}
		}
	}
	if err := s.checkQuota(ctx, client, account, total, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	slices.Sort(previous)
	return slices.Compact(previous), nil
}
