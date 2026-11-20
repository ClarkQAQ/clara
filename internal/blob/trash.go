package blob

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara-cloud/ent"
	storedblob "clara-cloud/ent/blob"
	"clara-cloud/ent/predicate"
	"clara-cloud/ent/storagechange"
	"clara-cloud/ent/storagegrant"
	"clara-cloud/ent/trashfile"
	"clara-cloud/ent/trashitem"
	"clara-code/pkg/util/id"
	"entgo.io/ent/dialect"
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
	return s.writeAccount(ctx, account, s.kind != Space, func(tx *ent.Tx) error {
		client := tx.Client()
		entry, err := s.stat(ctx, client, account, name)
		if err != nil {
			return err
		}
		if entry.Mode.IsDir() && !recursive {
			filter := descendantPaths(name + "/")
			hasChildren, err := s.nodes(client, account).Where(filter).Exist(ctx)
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

func (s *ScopedStore) removeTree(ctx context.Context, tx *ent.Tx, account string, entry Entry) error {
	entries, err := s.subtreeFiles(ctx, tx.Client(), account, entry.Path)
	if err != nil {
		return err
	}
	now := time.Now()
	if s.kind == Space {
		if err := s.trashTree(ctx, tx, account, entry, entries, now); err != nil {
			return err
		}
	}
	if err := s.deleteTree(ctx, tx, account, entry.Path); err != nil {
		return err
	}
	if (s.kind == Skills || s.kind == Knowledge) && path.Dir(entry.Path) == "/" {
		if err := s.removeRootGrants(ctx, tx, account, entries); err != nil {
			return err
		}
	}
	if s.kind != Space {
		return s.releaseBlobs(ctx, tx, fileDigests(entries), now.UnixMilli())
	}
	return nil
}

func (s *ScopedStore) trashTree(ctx context.Context, tx *ent.Tx, account string, entry Entry, entries []fileEntry, now time.Time) error {
	var size int64
	for _, item := range entries {
		size += item.Size
	}
	key := id.New("trash")
	display := strings.ToValidUTF8(entry.Path, string(unicode.ReplacementChar))
	if err := tx.TrashItem.Create().SetID(key).SetAccountID(account).SetKind(string(s.kind)).
		SetPath(display).SetDirectory(entry.Mode.IsDir()).SetSize(size).
		SetDeletedAt(now.UnixMilli()).SetExpiresAt(now.Add(s.retention).UnixMilli()).Exec(ctx); err != nil {
		return err
	}
	for batch := range slices.Chunk(entries, fileBatchSize) {
		builders := make([]*ent.TrashFileCreate, 0, len(batch))
		for _, item := range batch {
			meta, err := encodeMeta(item.Meta)
			if err != nil {
				return err
			}
			builders = append(builders, tx.TrashFile.Create().SetItemID(key).SetPath([]byte(item.Path)).
				SetMode(int64(item.Mode)).SetModifiedAt(item.Modified.UnixMilli()).SetNillableDigest(item.digest).
				SetNodeID(item.id).SetMeta(meta).SetMetaRevision(item.MetaRevision).SetSearchText(item.text))
		}
		if err := tx.TrashFile.CreateBulk(builders...).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListTrash(ctx context.Context, account, cursor string, limit int) ([]TrashItem, error) {
	if limit < 1 || limit > 1001 || len(cursor) > 128 {
		return nil, fs.ErrInvalid
	}
	var items []TrashItem
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		query := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account), trashitem.KindEQ(string(Space)),
			trashitem.ExpiresAtGT(time.Now().UnixMilli()))
		if cursor != "" {
			query.Where(trashitem.IDLT(cursor))
		}
		rows, err := query.Order(ent.Desc(trashitem.FieldID)).Limit(limit).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			name := row.Path
			if !utf8.ValidString(name) || strings.ContainsRune(name, unicode.ReplacementChar) {
				root, err := row.QueryTrashFiles().Order(ent.Asc(trashfile.FieldPath)).First(ctx)
				if err == nil {
					name = string(root.Path)
				} else if !ent.IsNotFound(err) {
					return err
				}
			}
			items = append(items, TrashItem{
				ID: row.ID, Scope: Scope(row.Kind), Path: name, Directory: row.Directory, Size: row.Size,
				DeletedAt: time.UnixMilli(row.DeletedAt), ExpiresAt: time.UnixMilli(row.ExpiresAt),
			})
		}
		return nil
	})
	return items, err
}

func (s *Store) RestoreTrash(ctx context.Context, account, key string) error {
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		query := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account), trashitem.IDEQ(key), trashitem.KindEQ(string(Space)),
			trashitem.ExpiresAtGT(time.Now().UnixMilli()))
		if s.db.Dialect() == dialect.Postgres {
			query.ForUpdate()
		}
		item, err := query.Only(ctx)
		if err != nil {
			return fileError(err)
		}
		files, err := item.QueryTrashFiles().Order(ent.Asc(trashfile.FieldPath)).All(ctx)
		if err != nil {
			return err
		}
		name := item.Path
		if len(files) > 0 {
			name = string(files[0].Path)
		}
		if _, err := s.mutableTree(name); err != nil {
			return err
		}
		if err := s.checkMissing(ctx, tx.Client(), account, name); err != nil {
			return err
		}
		if err := s.makeDirs(ctx, tx, account, path.Dir(name), 0755); err != nil {
			if errors.Is(err, fs.ErrInvalid) {
				return fs.ErrExist
			}
			return err
		}
		entries := make([]fileEntry, 0, len(files))
		for _, item := range files {
			entry := activeEntry(item.NodeID, item.Path, item.Mode, item.ModifiedAt, item.Digest, nil)
			entry.restore = true
			entry.MetaRevision = item.MetaRevision
			entry.text = item.SearchText
			_ = json.Unmarshal(item.Meta, &entry.Meta)
			entries = append(entries, entry)
		}
		if err := s.createFiles(ctx, tx, account, entries); err != nil {
			return err
		}
		return fileError(tx.TrashItem.DeleteOneID(key).Exec(ctx))
	})
}

func (s *Store) PurgeTrash(ctx context.Context, account, key string) error {
	return s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		return purgeTrash(ctx, tx, time.Now(), true, trashitem.AccountIDEQ(account), trashitem.IDEQ(key), trashitem.KindEQ(string(Space)))
	})
}

func (s *Store) ClearTrash(ctx context.Context, account string) error {
	err := s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		return purgeTrash(ctx, tx, time.Now(), false, trashitem.AccountIDEQ(account), trashitem.KindEQ(string(Space)))
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) PurgeExpiredTrash(ctx context.Context, now time.Time) error {
	return s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if err := purgeTrash(ctx, tx, now, false, trashitem.ExpiresAtLTE(now.UnixMilli())); err != nil {
			return err
		}
		_, err := tx.StorageChange.Delete().Where(storagechange.CreatedAtLT(now.Add(-s.retention).UnixMilli())).Exec(ctx)
		return err
	})
}

func purgeTrash(ctx context.Context, tx *ent.Tx, now time.Time, required bool, filters ...predicate.TrashItem) error {
	if _, err := tx.Blob.Update().Where(storedblob.HasTrashFilesWith(trashfile.HasItemWith(filters...))).
		SetTouchedAt(now.UnixMilli()).Save(ctx); err != nil {
		return err
	}
	var nodeIDs []int64
	if err := tx.TrashFile.Query().Where(trashfile.NodeIDGT(0), trashfile.HasItemWith(filters...)).Select(trashfile.FieldNodeID).
		Scan(ctx, &nodeIDs); err != nil {
		return err
	}
	for batch := range slices.Chunk(nodeIDs, fileBatchSize) {
		if _, err := tx.StorageGrant.Delete().Where(storagegrant.NodeIDIn(batch...)).Exec(ctx); err != nil {
			return err
		}
	}
	count, err := tx.TrashItem.Delete().Where(filters...).Exec(ctx)
	if err == nil && required && count == 0 {
		return fs.ErrNotExist
	}
	return err
}

func (s *ScopedStore) removeRootGrants(ctx context.Context, tx *ent.Tx, account string, entries []fileEntry) error {
	if len(entries) == 0 {
		return nil
	}
	nodeID := entries[0].id
	rows, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(nodeID), storagegrant.OwnerIDEQ(account)).All(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	if _, err := tx.StorageGrant.Delete().Where(storagegrant.NodeIDEQ(nodeID), storagegrant.OwnerIDEQ(account)).Exec(ctx); err != nil {
		return err
	}
	store := &Store{ScopedStore: s}
	for _, row := range rows {
		if err := store.releaseSkillVersion(ctx, tx, row, row.SkillVersion); err != nil {
			return err
		}
		if err := store.recordShareActivity(ctx, tx, nodeID, row.AccountID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CleanUnreferenced(ctx context.Context, before time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unreferenced := storedblob.And(
		storedblob.TouchedAtLT(before.UnixMilli()),
		storedblob.Not(storedblob.HasFiles()),
		storedblob.Not(storedblob.HasSpecialFiles()),
		storedblob.Not(storedblob.HasTrashFiles()),
	)
	keys, err := s.db.Blob.Query().Where(unreferenced).Limit(256).IDs(ctx)
	if err != nil {
		return err
	}
	var failures error
	if backend, ok := s.backend.(local); ok {
		failures = s.db.Write(ctx, func(tx *ent.Tx) error {
			if err := s.db.LockInstallation(ctx, tx); err != nil {
				return err
			}
			return backend.cleanTemps(before)
		})
	}
	for _, key := range keys {
		err := s.db.Write(ctx, func(tx *ent.Tx) error {
			if err := s.db.LockInstallation(ctx, tx); err != nil {
				return err
			}
			count, err := tx.Blob.Delete().Where(storedblob.IDEQ(key), unreferenced).Exec(ctx)
			if count == 0 || err != nil {
				return err
			}
			return s.backend.remove(ctx, key)
		})
		failures = errors.Join(failures, err)
	}
	return failures
}
