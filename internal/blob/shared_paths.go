package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"entgo.io/ent/dialect/sql"
)

const sharedMount = "/mnt/shared"

type shareWriteKey struct{}

type shareWriteCheck struct {
	actor, root string
	id          int64
}

func (c shareWriteCheck) verify(ctx context.Context, client *ent.Client, owner string) error {
	access, err := resolveShare(ctx, client, c.actor, c.id, true)
	if err != nil {
		return err
	}
	if access.node.AccountID != owner || string(access.node.Path) != c.root {
		return ErrVersionConflict
	}
	return nil
}

func sharePath(access shareAccess, name string) (string, error) {
	name, err := Clean(name)
	if err != nil {
		return "", err
	}
	if name != "/" && !fs.FileMode(access.node.Mode).IsDir() {
		return "", fs.ErrNotExist
	}
	physical := path.Join(string(access.node.Path), name)
	if Scope(access.node.Kind) == Space && !FilePathShareable(physical) {
		return "", fs.ErrNotExist
	}
	return physical, nil
}

func shareableFilePathCondition(column string) *sql.Predicate {
	protected := make([]*sql.Predicate, 0, len(privateWorkspacePaths))
	for _, private := range privateWorkspacePaths {
		protected = append(protected, sql.EQ(column, []byte(private)), pathRange(column, private+"/"))
	}
	return sql.Not(sql.Or(protected...))
}

func (s *Store) withSharedRead(ctx context.Context, actor, rawID, name string, pinned bool, run func(*ent.Client, *ScopedStore, string, string, string) error) error {
	id, err := storageID(rawID)
	if err != nil {
		return err
	}
	return s.db.Read(ctx, func(tx *ent.Tx) error {
		access, err := resolveShare(ctx, tx.Client(), actor, id, false)
		if err != nil {
			return err
		}
		physical, err := sharePath(access, name)
		if err != nil {
			return err
		}
		root := string(access.node.Path)
		scope := Scope(access.node.Kind)
		if pinned {
			if scope != Skills || access.grant.SkillVersion == "" {
				return fs.ErrNotExist
			}
			snapshot := skillVersionPath(rawID, access.grant.SkillVersion)
			physical, root, scope = viewPath(snapshot, root, physical), snapshot, sharedSkillSnapshot
		}
		return run(tx.Client(), s.Scope(scope), access.node.AccountID, physical, root)
	})
}

func (s *Store) sharedStat(ctx context.Context, actor, id, name string, pinned bool) (Entry, error) {
	var result Entry
	err := s.withSharedRead(ctx, actor, id, name, pinned, func(client *ent.Client, store *ScopedStore, owner, physical, root string) error {
		entry, err := store.stat(ctx, client, owner, physical)
		entry.Path = viewPath("/", root, entry.Path)
		result = entry
		return err
	})
	return result, err
}

func (s *Store) sharedList(ctx context.Context, actor, id, name string, pinned bool) ([]Entry, error) {
	var result []Entry
	err := s.withSharedRead(ctx, actor, id, name, pinned, func(client *ent.Client, store *ScopedStore, owner, physical, root string) error {
		if err := store.isDirectory(ctx, client, owner, physical); err != nil {
			return err
		}
		children := store.children(physical + "/")
		rows, err := store.listFiles(ctx, client, owner, func(selector *sql.Selector) {
			children(selector)
			if store.kind == Space {
				selector.Where(shareableFilePathCondition(selector.C(file.FieldPath)))
			}
		}, MaxTreeEntries+1, ent.Asc(file.FieldPath))
		if err != nil {
			return err
		}
		if len(rows) > MaxTreeEntries {
			return ErrTreeLimit
		}
		result = make([]Entry, 0, len(rows))
		for _, row := range rows {
			row.Path = viewPath("/", root, row.Path)
			result = append(result, store.entryView(row))
		}
		return nil
	})
	return result, err
}

func (s *Store) sharedFile(ctx context.Context, actor, id, name string, pinned bool) (fileEntry, error) {
	var result fileEntry
	err := s.withSharedRead(ctx, actor, id, name, pinned, func(client *ent.Client, store *ScopedStore, owner, physical, _ string) error {
		entry, err := store.findFile(ctx, client, owner, physical)
		if err == nil && entry.digest == nil {
			return fs.ErrInvalid
		}
		result = entry
		return err
	})
	return result, err
}

func (s *Store) sharedReadVersion(ctx context.Context, actor, id, name string, pinned bool) ([]byte, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, err := s.sharedFile(ctx, actor, id, name, pinned)
	if err != nil {
		return nil, "", err
	}
	body, err := s.readFileBlob(ctx, entry.Path, *entry.digest, entry.Size, entry.checksum)
	return body, *entry.digest, err
}

func (s *Store) SharedStat(ctx context.Context, actor, id, name string) (Entry, error) {
	return s.sharedStat(ctx, actor, id, name, false)
}

func (s *Store) SharedList(ctx context.Context, actor, id, name string) ([]Entry, error) {
	return s.sharedList(ctx, actor, id, name, false)
}

func (s *Store) SharedReadVersion(ctx context.Context, actor, id, name string) ([]byte, string, error) {
	return s.sharedReadVersion(ctx, actor, id, name, false)
}

func (s *Store) SharedRevision(ctx context.Context, actor, id, name string) (string, error) {
	entry, err := s.sharedFile(ctx, actor, id, name, false)
	if err != nil {
		return "", err
	}
	return *entry.digest, nil
}

func (s *Store) SharedDownloadMetadata(ctx context.Context, actor, id, name string) (DownloadContent, error) {
	return s.sharedDownloadMetadata(ctx, actor, id, name, false)
}

func (s *Store) sharedDownloadMetadata(ctx context.Context, actor, id, name string, pinned bool) (DownloadContent, error) {
	entry, err := s.sharedFile(ctx, actor, id, name, pinned)
	if err != nil {
		return DownloadContent{}, err
	}
	return DownloadContent{Entry: entry.Entry, Revision: *entry.digest, checksum: entry.checksum}, nil
}

func (s *Store) withSharedWrite(ctx context.Context, actor, rawID, name string, rootWrite bool, run func(context.Context, *ScopedStore, string, string, shareAccess) error) error {
	id, err := storageID(rawID)
	if err != nil {
		return err
	}
	var access shareAccess
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		access, err = resolveShare(ctx, tx.Client(), actor, id, true)
		return err
	})
	if err != nil {
		return err
	}
	physical, err := sharePath(access, name)
	if err != nil {
		return err
	}
	root := string(access.node.Path)
	if physical == root && !rootWrite {
		return fs.ErrPermission
	}
	ctx = context.WithValue(ctx, shareWriteKey{}, shareWriteCheck{actor: actor, root: root, id: id})
	return run(ctx, s.Scope(Scope(access.node.Kind)), access.node.AccountID, physical, access)
}

func (s *Store) SharedWrite(ctx context.Context, actor, id, name string, body []byte, mode fs.FileMode, parents, overwrite bool, revision string) error {
	return s.withSharedWrite(ctx, actor, id, name, true, func(ctx context.Context, store *ScopedStore, owner, physical string, _ shareAccess) error {
		return store.write(ctx, owner, physical, body, mode, parents, overwrite, revision)
	})
}

func (s *Store) SharedWriteStream(ctx context.Context, actor, id, name string, body io.Reader, mode fs.FileMode, parents, overwrite bool, revision string) (string, error) {
	var result string
	err := s.withSharedWrite(ctx, actor, id, name, true, func(ctx context.Context, store *ScopedStore, owner, physical string, _ shareAccess) error {
		var err error
		result, err = store.WriteStream(ctx, owner, physical, body, mode, parents, overwrite, revision)
		return err
	})
	return result, err
}

func (s *Store) SharedMkdir(ctx context.Context, actor, id, name string, mode fs.FileMode, parents bool) error {
	return s.withSharedWrite(ctx, actor, id, name, false, func(ctx context.Context, store *ScopedStore, owner, physical string, _ shareAccess) error {
		return store.Mkdir(ctx, owner, physical, mode, parents)
	})
}

func (s *Store) SharedRemove(ctx context.Context, actor, id, name string, recursive bool) error {
	return s.withSharedWrite(ctx, actor, id, name, false, func(ctx context.Context, store *ScopedStore, owner, physical string, _ shareAccess) error {
		return store.Remove(ctx, owner, physical, recursive)
	})
}

func (s *Store) SharedRename(ctx context.Context, actor, id, from, to string, overwrite bool) error {
	return s.withSharedWrite(ctx, actor, id, from, false, func(ctx context.Context, store *ScopedStore, owner, physical string, access shareAccess) error {
		destination, err := sharePath(access, to)
		if err != nil {
			return err
		}
		if destination == string(access.node.Path) {
			return fs.ErrPermission
		}
		if overwrite {
			return store.RenameReplacing(ctx, owner, physical, destination)
		}
		return store.Rename(ctx, owner, physical, destination)
	})
}

func (s *Store) SharedPatchMeta(ctx context.Context, actor, id, name string, patch map[string]any, expected int64) (Entry, error) {
	var result Entry
	err := s.withSharedWrite(ctx, actor, id, name, true, func(ctx context.Context, store *ScopedStore, owner, physical string, access shareAccess) error {
		var err error
		result, err = store.PatchMeta(ctx, owner, physical, patch, expected)
		result.Path = viewPath("/", string(access.node.Path), result.Path)
		return err
	})
	return result, err
}

func (s *Store) SharedRoots(ctx context.Context, actor string) ([]SearchRoot, error) {
	return s.sharedRoots(ctx, actor, false)
}

func (s *Store) sharedRoots(ctx context.Context, actor string, pinned bool) ([]SearchRoot, error) {
	var roots []SearchRoot
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		rows, err := s.recipientShares(ctx, tx.Client(), actor, true)
		if err != nil {
			return err
		}
		for _, row := range rows {
			node, err := loadShareNode(ctx, tx.Client(), row.NodeID, false)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			id := nodeEntry(node).ID
			root := SearchRoot{Account: node.AccountID, Scope: Scope(node.Kind), Path: string(node.Path), Virtual: path.Join(sharedMount, id), Name: path.Base(string(node.Path))}
			if pinned {
				if root.Scope != Skills || row.SkillVersion == "" {
					continue
				}
				root.Scope, root.Path, root.Virtual = sharedSkillSnapshot, skillVersionPath(id, row.SkillVersion), path.Join(sharedSkillMount, id)
			}
			roots = append(roots, root)
		}
		return nil
	})
	return roots, err
}

func (s *Store) permittedSearchRoots(ctx context.Context, client *ent.Client, actor string, roots []SearchRoot) ([]SearchRoot, error) {
	if err := activeStorageAccount(ctx, client, actor); err != nil {
		return nil, err
	}
	permitted := make([]SearchRoot, 0, len(roots))
	for _, root := range roots {
		if root.Scope == Knowledge || root.Scope == sharedSkillSnapshot {
			continue
		}
		if root.Scope == ProjectInstructions {
			if root.Account != actor || !validProjectInstructionsFile(root.Path) {
				continue
			}
			err := requireProjectInstructions(ctx, client, actor, root.Path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		if root.Account == actor {
			permitted = append(permitted, root)
			continue
		}
		relative, ok := strings.CutPrefix(root.Virtual, sharedMount+"/")
		if !ok {
			continue
		}
		rawID, suffix, _ := strings.Cut(relative, "/")
		id, err := storageID(rawID)
		if err != nil {
			continue
		}
		access, err := resolveShare(ctx, client, actor, id, false)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		physical, err := sharePath(access, "/"+suffix)
		if err == nil && access.node.AccountID == root.Account && Scope(access.node.Kind) == root.Scope && root.Path == physical {
			permitted = append(permitted, root)
		}
	}
	return permitted, nil
}
