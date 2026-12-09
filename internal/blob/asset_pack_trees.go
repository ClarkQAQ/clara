package blob

import (
	"context"
	"io"
	"io/fs"
	"path"

	"clara/internal/db/ent"
)

func packRelative(name string) (string, error) {
	clean, err := Clean(name)
	if err != nil {
		return "", err
	}
	if clean != name {
		return "", fs.ErrInvalid
	}
	return clean, nil
}

func (s *ScopedStore) packTrees(ctx context.Context, client *ent.Client, owner, root string, names []string, export bool) (map[string][]treeEntry, error) {
	if len(names) > MaxTreeEntries {
		return nil, ErrTreeLimit
	}
	result := make(map[string][]treeEntry, len(names))
	remaining, bytes := MaxTreeEntries, int64(MaxTreeBytes)
	for _, name := range names {
		if _, err := packRelative(name); err != nil {
			return nil, err
		}
		location, err := s.clean(path.Join(root, name))
		if err != nil {
			return nil, err
		}
		if _, seen := result[name]; seen {
			return nil, fs.ErrInvalid
		}
		entries, err := s.readTreeEntries(ctx, client, owner, location, remaining)
		if err != nil {
			return nil, err
		}
		remaining -= len(entries)
		if export {
			if len(entries) == 0 {
				return nil, fs.ErrNotExist
			}
			for _, entry := range entries {
				bytes -= entry.size
				if bytes < 0 {
					return nil, ErrTreeLimit
				}
			}
		}
		result[name] = entries
	}
	return result, nil
}

func (s *Store) PackTreeVersions(ctx context.Context, actor, id string, roots []string) (map[string]string, error) {
	versions := make(map[string]string, len(roots))
	err := s.withPackRead(ctx, actor, id, "/", func(client *ent.Client, store *ScopedStore, owner, root, _ string) error {
		trees, err := store.packTrees(ctx, client, owner, root, roots, false)
		if err != nil {
			return err
		}
		for name, entries := range trees {
			versions[name] = versionFor(entries)
		}
		return nil
	})
	return versions, err
}

func (s *Store) VisitPackTreeContentVersion(ctx context.Context, actor, id string, roots []string, expected string, visit func(string, Entry, io.Reader) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var snapshot map[string][]treeEntry
	err := s.withPackRead(ctx, actor, id, "/", func(client *ent.Client, store *ScopedStore, owner, root, _ string) error {
		var err error
		snapshot, err = store.packTrees(ctx, client, owner, root, roots, true)
		return err
	})
	if err != nil {
		return err
	}
	return s.ScopedStore.visitTreeSnapshot(ctx, roots, expected, snapshot, visit)
}

func (s *Store) ReplacePackTrees(ctx context.Context, actor, id string, updates []TreeUpdate) error {
	return s.withPackWriteRoot(ctx, actor, id, func(ctx context.Context, store *ScopedStore, owner, root string) error {
		if store.kind != SkillPacks {
			return fs.ErrInvalid
		}
		physical := make([]TreeUpdate, 0, len(updates))
		for _, update := range updates {
			name, err := packRelative(update.Root)
			if err != nil || name == "/" || path.Dir(name) != "/" {
				return fs.ErrInvalid
			}
			update.Root = path.Join(root, name)
			physical = append(physical, update)
		}
		return store.ReplaceTrees(ctx, owner, physical)
	})
}
