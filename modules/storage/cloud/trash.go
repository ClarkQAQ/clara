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

	ent "clara/ent/cloud"
	storedblob "clara/ent/cloud/blob"
	"clara/ent/cloud/chatfileupload"
	ref "clara/ent/cloud/conversationfilereference"
	"clara/ent/cloud/file"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/sharelink"
	"clara/ent/cloud/storagechange"
	"clara/ent/cloud/storagegrant"
	"clara/ent/cloud/trashfile"
	"clara/ent/cloud/trashitem"
	"clara/pkg/util/id"
	"entgo.io/ent/dialect"
)

var ErrDirectoryNotEmpty = errors.New("directory is not empty")

type TrashItem struct {
	libraryKind string
	ID          string
	Path        string
	Directory   bool
	Size        int64
	DeletedAt   time.Time
	ExpiresAt   time.Time
}

const trashCursorPrefix = "v1:"

func (item TrashItem) Cursor() string {
	return trashCursorPrefix + strconv.FormatInt(item.DeletedAt.UnixMilli(), 10) + ":" + item.ID
}

func (item TrashItem) LibraryKind() string {
	if item.libraryKind != "" {
		return item.libraryKind
	}
	if item.Directory {
		return "folder"
	}
	kind, _ := libraryMedia(item.Path)
	return kind
}

func (s *storage) TrashRetention() time.Duration { return s.limits().TrashRetention }

func (s *ScopedStore) Remove(ctx context.Context, account, name string, recursive bool) error {
	name, err := s.mutableTree(name)
	if err != nil {
		return err
	}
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
	if err == nil && !hasChildren && s.kind == Space {
		id, resolveErr := ResolveFileID(ctx, client, entry.ID)
		if resolveErr != nil {
			return resolveErr
		}
		hasChildren, err = client.File.Query().Where(file.AccountIDEQ(account), file.LibraryParentIDEQ(id)).Exist(ctx)
	}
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
	return s.removeEntries(ctx, tx, account, entry, entries)
}

func (s *ScopedStore) removeEntries(ctx context.Context, tx *ent.Tx, account string, entry Entry, entries []fileEntry) error {
	if s.kind == Space && s.conversation != "" {
		visible := entries[:0]
		for _, item := range entries {
			if !item.hidden {
				visible = append(visible, item)
				continue
			}
			if err := s.purgeChatNode(ctx, tx, item.id, item.digest); err != nil {
				return err
			}
		}
		entries = visible
		if len(entries) == 0 {
			return nil
		}
	}
	now := time.Now()
	if s.kind == Space {
		if err := s.trashTree(ctx, tx, account, entry, entries, now); err != nil {
			return err
		}
	}
	if err := s.deleteTreeMatching(ctx, tx, account, entry.Path, len(entries)); err != nil {
		return err
	}
	if s.kind != Space {
		if scopePolicies[string(s.kind)] != nil {
			ids := make([]int64, len(entries))
			for i, entry := range entries {
				ids[i] = entry.id
			}
			if err := purgeNodeLinks(ctx, tx, ids); err != nil {
				return err
			}
		}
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
	if err := tx.TrashItem.Create().SetID(key).SetAccountID(account).
		SetPath(display).SetDirectory(entry.Mode.IsDir()).SetSize(size).
		SetDeletedAt(now.UnixMilli()).SetExpiresAt(now.Add(s.TrashRetention()).UnixMilli()).Exec(ctx); err != nil {
		return err
	}
	if err := s.saveTrashFiles(ctx, tx, key, entries); err != nil {
		return err
	}
	return s.recordSharedTreeActivity(ctx, tx, entries)
}

func (s *ScopedStore) saveTrashFiles(ctx context.Context, tx *ent.Tx, key string, entries []fileEntry) error {
	for batch := range slices.Chunk(entries, fileBatchSize) {
		builders := make([]*ent.TrashFileCreate, 0, len(batch))
		for _, item := range batch {
			meta, err := encodeMeta(item.Meta)
			if err != nil {
				return err
			}
			builders = append(builders, tx.TrashFile.Create().SetItemID(key).SetPath([]byte(item.Path)).SetCreatorID(item.creatorID).
				SetLibraryParentID(item.libraryParentID).SetCreatedAt(item.createdAt).SetLibrarySource(item.librarySource).SetMediaClass(item.libraryKind).
				SetMode(int64(item.Mode)).SetModifiedAt(item.Modified.UnixMilli()).SetNillableDigest(item.digest).
				SetNodeID(item.id).SetPublicID(item.ID).SetMeta(meta).SetMetaRevision(item.MetaRevision).SetOkfHeader(item.header).
				SetOriginConversationID(item.originConversationID).SetOriginConversationTitle(item.originConversationTitle))
		}
		if err := tx.TrashFile.CreateBulk(builders...).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListTrash(ctx context.Context, account, cursor string, limit int) ([]TrashItem, error) {
	return s.SearchTrash(ctx, account, "", cursor, limit)
}

func (s *Store) SearchTrash(ctx context.Context, account, term, cursor string, limit int) ([]TrashItem, error) {
	if limit < 1 || limit > 1001 || len(cursor) > 128 {
		return nil, fs.ErrInvalid
	}
	term = strings.TrimSpace(term)
	var items []TrashItem
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		query := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account),
			trashitem.ExpiresAtGT(time.Now().UnixMilli()))
		if term != "" {
			query.Where(trashitem.PathContainsFold(term))
		}
		if cursor != "" {
			deletedAt, key, err := trashBoundary(cursor)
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
			if !utf8.ValidString(name) || strings.ContainsRune(name, unicode.ReplacementChar) {
				root, err := row.QueryTrashFiles().Order(ent.Asc(trashfile.FieldPath)).First(ctx)
				if err == nil {
					name = string(root.Path)
				} else if !ent.IsNotFound(err) {
					return err
				}
			}
			items = append(items, TrashItem{
				ID: row.ID, Path: name, Directory: row.Directory, Size: row.Size,
				DeletedAt: time.UnixMilli(row.DeletedAt), ExpiresAt: time.UnixMilli(row.ExpiresAt),
			})
		}
		return loadTrashKinds(ctx, tx, items)
	})
	return items, err
}

// Resolve only the root of each deleted tree, including paths with non-UTF-8 bytes.
func loadTrashKinds(ctx context.Context, tx *ent.Tx, items []TrashItem) error {
	for batch := range slices.Chunk(items, fileBatchSize) {
		var roots []predicate.TrashFile
		byID := make(map[string]*TrashItem, len(batch))
		for i := range batch {
			item := &batch[i]
			byID[item.ID] = item
			roots = append(roots, trashfile.And(trashfile.ItemIDEQ(item.ID), trashfile.PathEQ([]byte(item.Path))))
		}
		files, err := tx.TrashFile.Query().Where(trashfile.Or(roots...)).
			Select(trashfile.FieldItemID, trashfile.FieldMediaClass).All(ctx)
		if err != nil {
			return err
		}
		for _, f := range files {
			byID[f.ItemID].libraryKind = f.MediaClass
		}
	}
	return nil
}

func trashBoundary(cursor string) (int64, string, error) {
	raw, ok := strings.CutPrefix(cursor, trashCursorPrefix)
	stamp, key, split := strings.Cut(raw, ":")
	deletedAt, err := strconv.ParseInt(stamp, 10, 64)
	if !ok || !split || key == "" || err != nil || deletedAt < 0 {
		return 0, "", fs.ErrInvalid
	}
	return deletedAt, key, nil
}

func (s *Store) RestoreTrash(ctx context.Context, account, key string) error {
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		query := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account), trashitem.IDEQ(key),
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
		if len(files) == 0 {
			return fs.ErrNotExist
		}
		name := string(files[0].Path)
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
		for _, f := range files {
			entry := activeEntry(f.NodeID, f.Path, f.Mode, f.ModifiedAt, f.Digest, nil)
			entry.ID = f.PublicID
			entry.creatorID = f.CreatorID
			entry.libraryKind = f.MediaClass
			entry.restore = true
			entry.MetaRevision = f.MetaRevision
			entry.libraryParentID, entry.createdAt, entry.librarySource = f.LibraryParentID, f.CreatedAt, f.LibrarySource
			entry.header = f.OkfHeader
			entry.originConversationID = f.OriginConversationID
			entry.originConversationTitle = f.OriginConversationTitle
			_ = json.Unmarshal(f.Meta, &entry.Meta)
			entries = append(entries, entry)
		}
		if err := s.createFiles(ctx, tx, account, entries); err != nil {
			return err
		}
		if err := s.recordSharedTreeActivity(ctx, tx, entries); err != nil {
			return err
		}
		if item.Directory {
			s.db.NotifyAccountActivityAfterCommit(tx, account)
		}
		return fileError(tx.TrashItem.DeleteOneID(key).Exec(ctx))
	})
}

func (s *Store) PurgeTrash(ctx context.Context, account, key string) error {
	return s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		return s.purgeTrash(ctx, tx, time.Now(), true, trashitem.AccountIDEQ(account), trashitem.IDEQ(key))
	})
}

func (s *Store) ClearTrash(ctx context.Context, account string) error {
	err := s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		return s.purgeTrash(ctx, tx, time.Now(), false, trashitem.AccountIDEQ(account))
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
		expired := trashitem.ExpiresAtLTE(now.UnixMilli())
		if s.db.Dialect() == dialect.Postgres {
			// A concurrent restore holds the trash row while reusing the original node IDs.
			if _, err := tx.TrashItem.Query().Where(expired).Order(ent.Asc(trashitem.FieldID)).ForUpdate().IDs(ctx); err != nil {
				return err
			}
		}
		if err := s.purgeTrash(ctx, tx, now, false, expired); err != nil {
			return err
		}
		staleUploads := file.And(file.NamespaceEQ(string(Space)), file.LibraryHiddenEQ(true), file.OriginConversationIDEQ(""),
			file.ModifiedAtLTE(now.Add(-s.TrashRetention()).UnixMilli()))
		if _, err := tx.Blob.Update().Where(storedblob.HasFilesWith(staleUploads)).SetTouchedAt(now.UnixMilli()).Save(ctx); err != nil {
			return err
		}
		staleIDs, err := tx.File.Query().Where(staleUploads).IDs(ctx)
		if err != nil {
			return err
		}
		for batch := range slices.Chunk(staleIDs, fileBatchSize) {
			if _, err := tx.ChatFileUpload.Delete().Where(chatfileupload.NodeIDIn(batch...)).Exec(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.File.Delete().Where(staleUploads).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.StorageChange.Delete().Where(storagechange.CreatedAtLT(now.Add(-s.TrashRetention()).UnixMilli())).Exec(ctx)
		return err
	})
}

func DiscardChatOutputs(ctx context.Context, tx *ent.Tx, account, chat string) error {
	pending := file.And(file.AccountIDEQ(account), file.NamespaceEQ(string(ChatOutputs(chat))))
	if _, err := tx.Blob.Update().Where(storedblob.HasFilesWith(pending)).SetTouchedAt(time.Now().UnixMilli()).Save(ctx); err != nil {
		return err
	}
	_, err := tx.File.Delete().Where(pending).Exec(ctx)
	return err
}

func (s *Store) purgeTrash(ctx context.Context, tx *ent.Tx, now time.Time, required bool, filters ...predicate.TrashItem) error {
	if _, err := tx.Blob.Update().Where(storedblob.HasTrashFilesWith(trashfile.HasItemWith(filters...))).
		SetTouchedAt(now.UnixMilli()).Save(ctx); err != nil {
		return err
	}
	var nodeIDs []int64
	if err := tx.TrashFile.Query().Where(trashfile.NodeIDGT(0), trashfile.HasItemWith(filters...)).Select(trashfile.FieldNodeID).
		Scan(ctx, &nodeIDs); err != nil {
		return err
	}
	if err := purgeNodeLinks(ctx, tx, nodeIDs); err != nil {
		return err
	}
	count, err := tx.TrashItem.Delete().Where(filters...).Exec(ctx)
	if err == nil && required && count == 0 {
		return fs.ErrNotExist
	}
	return err
}

func purgeNodeLinks(ctx context.Context, tx *ent.Tx, nodeIDs []int64) error {
	for batch := range slices.Chunk(nodeIDs, fileBatchSize) {
		if _, err := tx.ChatFileUpload.Delete().Where(chatfileupload.NodeIDIn(batch...)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.ConversationFileReference.Delete().Where(ref.NodeIDIn(batch...)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.StorageGrant.Delete().Where(storagegrant.NodeIDIn(batch...)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.ShareLink.Delete().Where(sharelink.NodeIDIn(batch...)).Exec(ctx); err != nil {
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
		unreferencedObject(),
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
		_, err := s.collectObject(ctx, key, unreferenced)
		failures = errors.Join(failures, err)
	}
	return failures
}

// The caller holds mu. Check references under the upload lock immediately before removal.
func (s *Store) collectObject(ctx context.Context, key string, eligible predicate.Blob) (bool, error) {
	var removed bool
	err := s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		count, err := tx.Blob.Delete().Where(storedblob.IDEQ(key), eligible).Exec(ctx)
		if count == 0 || err != nil {
			return err
		}
		removed = true
		return s.removeBlob(ctx, key)
	})
	return removed, err
}
