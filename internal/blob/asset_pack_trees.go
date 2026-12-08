package blob

import (
	"context"
	"io"
	"io/fs"
	"path"
	"slices"
	"time"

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

func (s *Store) TransferPackItems(ctx context.Context, actor, id string, paths []string, move bool) error {
	if len(paths) == 0 || len(paths) > MaxTreeEntries {
		return fs.ErrInvalid
	}
	return s.withPackWriteRoot(ctx, actor, id, func(ctx context.Context, destination *ScopedStore, owner, root string) error {
		operation := "copy"
		if move {
			operation = "move"
		}
		ctx = capturePackHistory(ctx, destination.kind, operation)
		return s.db.Write(ctx, func(tx *ent.Tx) error {
			if err := s.db.LockInstallation(ctx, tx); err != nil {
				return err
			}
			owners := []string{actor, owner}
			slices.Sort(owners)
			for _, account := range slices.Compact(owners) {
				if _, err := s.db.LockAccount(ctx, tx, account); err != nil {
					return fileError(err)
				}
			}
			check := ctx.Value(shareWriteKey{}).(shareWriteCheck)
			if err := check.verify(ctx, tx.Client(), owner); err != nil {
				return err
			}
			if err := s.transferPackItems(ctx, tx, destination, actor, owner, root, paths, move); err != nil {
				return err
			}
			return ctx.Value(packHistoryKey{}).(*packHistory).save(ctx, tx, owner)
		})
	})
}

func (s *Store) transferPackItems(ctx context.Context, tx *ent.Tx, destination *ScopedStore, actor, owner, root string, paths []string, move bool) error {
	kind := Skills
	if destination.kind == StickerPacks {
		kind = Stickers
	}
	source := s.Scope(kind)
	client := tx.Client()
	transfers := make([][]fileEntry, 0, len(paths))
	selected, targets := make(map[string]bool, len(paths)), make(map[string]bool, len(paths))
	var bytes int64
	remaining := MaxTreeEntries
	for _, name := range paths {
		clean, err := source.clean(name)
		if err != nil || clean != name || name == "/" || selected[name] {
			return fs.ErrInvalid
		}
		selected[name] = true
		target := path.Join(root, path.Base(name))
		if targets[target] {
			return fs.ErrExist
		}
		targets[target] = true
		if err := destination.checkMissing(ctx, client, owner, target); err != nil {
			return err
		}
		if kind == Skills {
			if path.Dir(name) != "/" {
				return fs.ErrInvalid
			}
			manifest, err := source.findFile(ctx, client, actor, path.Join(name, "SKILL.md"))
			if err != nil {
				return err
			}
			if manifest.digest == nil {
				return fs.ErrInvalid
			}
		}
		entries, err := source.moveEntries(ctx, client, actor, name, target)
		if err != nil {
			return err
		}
		remaining -= len(entries)
		if remaining < 0 {
			return ErrTreeLimit
		}
		for _, entry := range entries {
			if err := destination.validateMovedPackEntry(ctx, entry); err != nil {
				return err
			}
			if entry.Size > MaxTreeBytes-bytes {
				return ErrTreeLimit
			}
			bytes += entry.Size
			if kind == Stickers && entry.digest != nil {
				if err := s.validateStoredSticker(ctx, entry); err != nil {
					return err
				}
			}
		}
		transfers = append(transfers, entries)
	}
	for name := range selected {
		for parent := path.Dir(name); parent != "/"; parent = path.Dir(parent) {
			if selected[parent] {
				return fs.ErrInvalid
			}
		}
	}
	if !move || owner != actor {
		if err := destination.checkQuota(ctx, client, owner, bytes, time.Now().UnixMilli()); err != nil {
			return err
		}
	}
	for _, transfer := range transfers {
		if move {
			if err := s.movePackEntries(ctx, tx, source, destination, actor, owner, transfer); err != nil {
				return err
			}
		} else if err := destination.createFiles(ctx, tx, owner, transfer); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) validateStoredSticker(ctx context.Context, entry fileEntry) error {
	reader, err := s.openVerified(ctx, *entry.digest, entry.Size, entry.checksum)
	if err != nil {
		return err
	}
	kind := StickerContentType(reader)
	if err := reader.Close(); err != nil {
		return err
	}
	if kind == "" {
		return ErrInvalidSticker
	}
	return nil
}

func (s *Store) movePackEntries(ctx context.Context, tx *ent.Tx, source, destination *ScopedStore, actor, owner string, entries []fileEntry) error {
	if err := source.removeRootGrants(ctx, tx, actor, entries); err != nil {
		return err
	}
	for _, entry := range entries {
		previous, err := tx.File.Get(ctx, entry.id)
		if err != nil {
			return fileError(err)
		}
		if err := source.recordChange(ctx, tx, actor, "remove", previous, "", true); err != nil {
			return err
		}
		item, err := tx.File.UpdateOneID(entry.id).SetKind(string(destination.kind)).SetAccountID(owner).
			SetPath([]byte(entry.Path)).Save(ctx)
		if err != nil {
			return fileError(err)
		}
		if err := destination.updateNodeIndex(ctx, tx, item); err != nil {
			return err
		}
		if err := destination.recordChange(ctx, tx, owner, "create", item, "", true); err != nil {
			return err
		}
	}
	return nil
}
