package blob

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"path"
	"slices"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	_ "golang.org/x/image/webp"
)

var ErrInvalidSticker = errors.New("invalid sticker image format")

func StickerContentType(reader io.Reader) string {
	cfg, format, err := image.DecodeConfig(reader)
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return ""
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
		return "image/" + format
	default:
		return ""
	}
}

func validateStickerSource(source contentSource) error {
	reader, err := source.open()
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

func validateStickerTreeFile(item TreeFile) error {
	if item.Source != nil {
		return validateStickerSource(item.Source.source())
	}
	if StickerContentType(bytes.NewReader(item.Body)) == "" {
		return ErrInvalidSticker
	}
	return nil
}

func (s *Store) PackStickerImportState(ctx context.Context, actor, id string, paths []string) (string, []string, error) {
	if len(paths) > MaxTreeEntries {
		return "", nil, ErrTreeLimit
	}
	version := ""
	existing := []string{}
	err := s.withPackRead(ctx, actor, id, "/", func(client *ent.Client, store *ScopedStore, owner, root, _ string) error {
		if store.kind != StickerPacks {
			return fs.ErrInvalid
		}
		entries, err := store.readTreeEntries(ctx, client, owner, root, MaxTreeEntries)
		if err != nil {
			return err
		}
		version = versionFor(entries)
		seen := make(map[string]bool, len(entries))
		for _, entry := range entries {
			seen[entry.Path] = true
		}
		for _, name := range paths {
			if clean, err := Clean(name); err != nil || clean != name || name == "/" {
				return fs.ErrInvalid
			}
			if seen[name] {
				existing = append(existing, name)
			}
		}
		return nil
	})
	slices.Sort(existing)
	return version, slices.Compact(existing), err
}

func (s *Store) MergePackStickerTree(ctx context.Context, actor, id string, files []TreeFile, expected string) error {
	return s.withPackWriteRoot(ctx, actor, id, func(ctx context.Context, store *ScopedStore, owner, root string) error {
		if store.kind != StickerPacks || expected == "" {
			return fs.ErrInvalid
		}
		remaining, remainingBytes := MaxTreeEntries, int64(MaxTreeBytes)
		prepared, err := store.prepareTree(ctx, TreeUpdate{Root: root, Files: files}, &remaining, &remainingBytes)
		if err != nil {
			return err
		}
		ctx = capturePackHistory(ctx, store.kind, "import")
		return store.writeUploads(ctx, owner, func(tx *ent.Tx, uploads *[]string) error {
			return store.mergePackStickerTree(ctx, tx, owner, root, expected, prepared, uploads)
		})
	})
}

func (s *ScopedStore) mergePackStickerTree(ctx context.Context, tx *ent.Tx, owner, root, expected string, prepared []treeEntry, uploads *[]string) error {
	client := tx.Client()
	previous, err := s.listFiles(ctx, client, owner, pathTree(root), MaxTreeEntries+1, ent.Asc(file.FieldPath))
	if err != nil {
		return err
	}
	if len(previous) > MaxTreeEntries {
		return ErrTreeLimit
	}
	if versionFor(treeEntriesFor(root, previous)) != expected {
		return ErrVersionConflict
	}
	byPath := make(map[string]fileEntry, len(previous))
	for _, entry := range previous {
		byPath[entry.Path] = entry
	}
	var delta int64
	added := 0
	for _, item := range prepared {
		old := byPath[path.Join(root, item.Path)]
		if old.id == 0 {
			added++
		} else if old.Mode.IsDir() != item.Mode.IsDir() {
			return fs.ErrInvalid
		}
		delta += item.size - old.Size
	}
	if len(previous)+added > MaxTreeEntries {
		return ErrTreeLimit
	}
	now := time.Now()
	if err := s.checkQuota(ctx, client, owner, delta, now.UnixMilli()); err != nil {
		return err
	}
	var created []fileEntry
	var released []string
	for _, item := range prepared {
		name := path.Join(root, item.Path)
		old := byPath[name]
		entry := fileEntry{Entry: Entry{Path: name, Mode: item.Mode, Modified: now}, id: old.id}
		changed := old.id == 0
		if !item.Mode.IsDir() {
			var key string
			if item.Source == nil {
				key, err = s.putBlob(ctx, tx, item.Body, now.UnixMilli(), uploads)
			} else {
				key, err = s.putBlobSource(ctx, tx, item.Source.source(), now.UnixMilli(), uploads)
			}
			if err != nil {
				return err
			}
			entry.digest = &key
			if old.digest != nil && *old.digest != key {
				released = append(released, *old.digest)
			}
			changed = old.digest == nil || *old.digest != key || old.Mode.Perm() != item.Mode.Perm()
		}
		if !changed {
			continue
		}
		if old.id == 0 {
			created = append(created, entry)
		} else if err := s.overwriteFile(ctx, tx, entry, old.header, true); err != nil {
			return err
		}
	}
	if err := s.createFiles(ctx, tx, owner, created); err != nil {
		return err
	}
	return s.releaseBlobs(ctx, tx, released, now.UnixMilli())
}

func (s *Store) SharedStickerDownloadMetadata(ctx context.Context, actor, id, name string) (DownloadContent, error) {
	return downloadSharedEntry(ctx, name, func(name string, run sharedReader) error {
		return s.withSharedRead(ctx, actor, id, name, func(client *ent.Client, store *ScopedStore, owner, physical, root string) error {
			if store.kind != StickerPacks {
				return fs.ErrNotExist
			}
			return run(client, store, owner, physical, root)
		})
	})
}

func (s *Store) SharedStickerOwners(ctx context.Context, tx *ent.Tx, ids []string) ([]string, error) {
	var owners []string
	for _, rawID := range ids {
		if !ValidFileID(rawID) {
			return nil, fs.ErrInvalid
		}
		node, err := tx.File.Query().Where(file.PublicIDEQ(rawID)).Only(ctx)
		if ent.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if isPackNode(node) && Scope(node.Kind) == StickerPacks {
			owners = append(owners, node.AccountID)
		}
	}
	slices.Sort(owners)
	return slices.Compact(owners), nil
}

// AttachSharedSticker snapshots an accepted sticker into the actor's conversation.
// The caller holds the receiver and source owner account locks.
func (s *Store) AttachSharedSticker(ctx context.Context, tx *ent.Tx, actor, conversation, title, rawID, sourcePath, targetPath, expectedRevision string) error {
	if conversation == "" || !IsConversationFilePath(targetPath) {
		return fs.ErrInvalid
	}
	id, err := ResolveFileID(ctx, tx.Client(), rawID)
	if err != nil {
		return err
	}
	access, err := resolveShare(ctx, tx.Client(), actor, id, false)
	if err != nil {
		return err
	}
	if Scope(access.node.Kind) != StickerPacks {
		return fs.ErrNotExist
	}
	physical, err := sharePath(access, sourcePath)
	if err != nil {
		return err
	}
	source, err := s.Scope(StickerPacks).findFile(ctx, tx.Client(), access.node.AccountID, physical)
	if err != nil {
		return err
	}
	if source.digest == nil {
		return fs.ErrInvalid
	}
	if expectedRevision != "" && *source.digest != expectedRevision {
		return ErrVersionConflict
	}
	return s.snapshotConversationFile(ctx, tx, actor, conversation, title, targetPath, source, time.Now(), "", false)
}
