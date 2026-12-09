package blob

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara/internal/db/ent"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/sharelink"
	"clara/internal/db/ent/storagechange"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/trashitem"
	"clara/internal/id"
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

const trashCursorPrefix = "v1:"

func (item TrashItem) Cursor() string {
	return trashCursorPrefix + strconv.FormatInt(item.DeletedAt.UnixMilli(), 10) + ":" + item.ID
}

func (s *storage) TrashRetention() time.Duration { return s.limits().TrashRetention }

func (s *ScopedStore) Remove(ctx context.Context, account, name string, recursive bool) error {
	name, err := s.mutableTree(name)
	if err != nil {
		return err
	}
	ctx = capturePackLifecycle(ctx, s.kind, name, "remove")
	return s.writeAccount(ctx, account, s.kind != Space, func(tx *ent.Tx) error {
		entry, err := s.stat(ctx, tx.Client(), account, name)
		if err != nil {
			return err
		}
		if err := s.checkRecursiveRemove(ctx, tx.Client(), account, entry, recursive); err != nil {
			return err
		}
		return s.removeTree(ctx, tx, account, entry)
	})
}

func (s *ScopedStore) checkRecursiveRemove(ctx context.Context, client *ent.Client, account string, entry Entry, recursive bool) error {
	if !entry.Mode.IsDir() || recursive {
		return nil
	}
	hasChildren, err := s.nodes(client, account).Where(descendantPaths(entry.Path + "/")).Exist(ctx)
	if err == nil && hasChildren {
		return ErrDirectoryNotEmpty
	}
	return err
}

func (s *ScopedStore) removeTree(ctx context.Context, tx *ent.Tx, account string, entry Entry) error {
	entries, err := s.subtreeFiles(ctx, tx.Client(), account, entry.Path)
	if err != nil {
		return err
	}
	now := time.Now()
	useTrash := s.kind == Space || s.kind == ConversationFiles
	if useTrash {
		if err := s.trashTree(ctx, tx, account, entry, entries, now); err != nil {
			return err
		}
	}
	if err := s.deleteTree(ctx, tx, account, entry.Path); err != nil {
		return err
	}
	if (s.kind == Knowledge || s.kind.isPack()) && path.Dir(entry.Path) == "/" {
		if err := s.removeRootGrants(ctx, tx, account, entries); err != nil {
			return err
		}
	}
	if !useTrash {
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
	if s.kind == ConversationFiles {
		display = "/Conversations/" + path.Base(display)
	}
	if err := tx.TrashItem.Create().SetID(key).SetAccountID(account).SetKind(string(s.kind)).
		SetPath(display).SetDirectory(entry.Mode.IsDir()).SetSize(size).
		SetDeletedAt(now.UnixMilli()).SetExpiresAt(now.Add(s.TrashRetention()).UnixMilli()).Exec(ctx); err != nil {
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
				SetNodeID(item.id).SetMeta(meta).SetMetaRevision(item.MetaRevision).SetSearchText(item.text).
				SetOriginConversationID(item.originConversationID).SetOriginConversationTitle(item.originConversationTitle))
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
		query := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account), recoverableTrashKind(),
			trashitem.ExpiresAtGT(time.Now().UnixMilli()))
		if cursor != "" {
			deletedAt, key, err := trashBoundary(ctx, tx, account, cursor)
			if err != nil {
				return err
			}
			query.Where(trashitem.Or(trashitem.DeletedAtLT(deletedAt),
				trashitem.And(trashitem.DeletedAtEQ(deletedAt), trashitem.IDLT(key))))
		}
		rows, err := query.Order(ent.Desc(trashitem.FieldDeletedAt, trashitem.FieldID)).Limit(limit).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			name := row.Path
			if row.Kind == string(Space) && (!utf8.ValidString(name) || strings.ContainsRune(name, unicode.ReplacementChar)) {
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

func trashBoundary(ctx context.Context, tx *ent.Tx, account, cursor string) (int64, string, error) {
	if raw, ok := strings.CutPrefix(cursor, trashCursorPrefix); ok {
		stamp, key, ok := strings.Cut(raw, ":")
		deletedAt, err := strconv.ParseInt(stamp, 10, 64)
		if !ok || key == "" || err != nil || deletedAt < 0 {
			return 0, "", fs.ErrInvalid
		}
		return deletedAt, key, nil
	}
	item, err := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account), recoverableTrashKind(), trashitem.IDEQ(cursor)).
		Select(trashitem.FieldDeletedAt).Only(ctx)
	if err == nil {
		return item.DeletedAt, cursor, nil
	}
	if !ent.IsNotFound(err) {
		return 0, "", err
	}
	// The legacy ID timestamp approximates the deletion boundary after the row is purged.
	parts := strings.SplitN(cursor, "_", 3)
	if len(parts) != 3 || parts[0] != "trash" || len(parts[2]) != 20 {
		return 0, "", fs.ErrInvalid
	}
	stamp, err := time.Parse("20060102T150405.000000000", parts[1])
	if err != nil {
		return 0, "", fs.ErrInvalid
	}
	return stamp.UnixMilli(), cursor, nil
}

func (s *Store) RestoreTrash(ctx context.Context, account, key string) error {
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		query := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account), trashitem.IDEQ(key), recoverableTrashKind(),
			trashitem.ExpiresAtGT(time.Now().UnixMilli()))
		if s.db.Dialect() == dialect.Postgres {
			query.ForUpdate()
		}
		item, err := query.Only(ctx)
		if err != nil {
			return fileError(err)
		}
		scope := s.Scope(Scope(item.Kind))
		files, err := item.QueryTrashFiles().Order(ent.Asc(trashfile.FieldPath)).All(ctx)
		if err != nil {
			return err
		}
		name := item.Path
		if len(files) > 0 {
			name = string(files[0].Path)
		}
		if _, err := scope.mutableTree(name); err != nil {
			return err
		}
		if err := scope.checkMissing(ctx, tx.Client(), account, name); err != nil {
			return err
		}
		if scope.kind == Space {
			if err := scope.makeDirs(ctx, tx, account, path.Dir(name), 0755); err != nil {
				if errors.Is(err, fs.ErrInvalid) {
					return fs.ErrExist
				}
				return err
			}
		}
		entries := make([]fileEntry, 0, len(files))
		for _, item := range files {
			entry := activeEntry(item.NodeID, item.Path, item.Mode, item.ModifiedAt, item.Digest, nil)
			entry.restore = true
			entry.MetaRevision = item.MetaRevision
			entry.text = item.SearchText
			entry.originConversationID = item.OriginConversationID
			entry.originConversationTitle = item.OriginConversationTitle
			_ = json.Unmarshal(item.Meta, &entry.Meta)
			entries = append(entries, entry)
		}
		if err := scope.createFiles(ctx, tx, account, entries); err != nil {
			return err
		}
		if scope.kind == Space && item.Directory {
			s.db.NotifyAccountActivityAfterCommit(tx, account)
		}
		return fileError(tx.TrashItem.DeleteOneID(key).Exec(ctx))
	})
}

func (s *Store) PurgeTrash(ctx context.Context, account, key string) error {
	return s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		return purgeTrash(ctx, tx, time.Now(), true, trashitem.AccountIDEQ(account), trashitem.IDEQ(key), recoverableTrashKind())
	})
}

func (s *Store) ClearTrash(ctx context.Context, account string) error {
	err := s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		return purgeTrash(ctx, tx, time.Now(), false, trashitem.AccountIDEQ(account), recoverableTrashKind())
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func recoverableTrashKind() predicate.TrashItem {
	return trashitem.KindIn(string(Space), string(ConversationFiles))
}

func (s *Store) PurgeExpiredTrash(ctx context.Context, now time.Time) error {
	return s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		expired := trashitem.ExpiresAtLTE(now.UnixMilli())
		if s.db.Dialect() == dialect.Postgres {
			// A concurrent restore holds the trash row while reusing the original node IDs.
			if _, err := tx.TrashItem.Query().Where(expired).Order(ent.Asc(trashitem.FieldID)).ForUpdate().IDs(ctx); err != nil {
				return err
			}
		}
		if err := purgeTrash(ctx, tx, now, false, expired); err != nil {
			return err
		}
		staleUploads := file.And(file.KindEQ(string(ConversationFiles)), file.OriginConversationIDEQ(""),
			file.ModifiedAtLTE(now.Add(-s.TrashRetention()).UnixMilli()))
		if _, err := tx.Blob.Update().Where(storedblob.HasFilesWith(staleUploads)).SetTouchedAt(now.UnixMilli()).Save(ctx); err != nil {
			return err
		}
		if _, err := tx.File.Delete().Where(staleUploads).Exec(ctx); err != nil {
			return err
		}
		_, err := tx.StorageChange.Delete().Where(storagechange.CreatedAtLT(now.Add(-s.TrashRetention()).UnixMilli())).Exec(ctx)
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
		if _, err := tx.ShareLink.Delete().Where(sharelink.NodeIDIn(batch...)).Exec(ctx); err != nil {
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
	if _, err := tx.ShareLink.Delete().Where(sharelink.NodeIDEQ(nodeID), sharelink.OwnerIDEQ(account)).Exec(ctx); err != nil {
		return err
	}
	rows, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(nodeID), storagegrant.OwnerIDEQ(account)).All(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	if _, err := tx.StorageGrant.Delete().Where(storagegrant.NodeIDEQ(nodeID), storagegrant.OwnerIDEQ(account)).Exec(ctx); err != nil {
		return err
	}
	store := &Store{ScopedStore: s}
	for _, row := range rows {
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
			return s.removeBlob(ctx, key)
		})
		failures = errors.Join(failures, err)
	}
	return failures
}
