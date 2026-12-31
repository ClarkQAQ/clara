package blob

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"time"

	ent "clara/ent/cloud"
	storedblob "clara/ent/cloud/blob"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/file"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/trashfile"
	"clara/ent/cloud/trashitem"
	store "clara/internal/store/cloud"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
)

type fileEntry struct {
	libraryParentID, createdAt int64
	librarySource, libraryKind string
	creatorID                  string
	hidden                     bool
	Entry
	id                      int64
	digest                  *string
	checksum                uint32
	header                  string
	imageMeta               json.RawMessage
	restore                 bool
	oldPath                 string
	originConversationID    string
	originConversationTitle string
}

func activeEntry(id int64, path []byte, mode, modified int64, digest *string, object *ent.Blob) fileEntry {
	entry := fileEntry{
		Entry:  Entry{Path: string(path), Mode: fs.FileMode(mode), Modified: time.UnixMilli(modified)},
		id:     id,
		digest: digest,
	}
	if object != nil {
		entry.Size = object.Size
		entry.checksum = uint32(object.Checksum)
		entry.imageMeta = object.ImageMeta
	}
	return entry
}

func nodeEntry(item *ent.File) fileEntry {
	entry := activeEntry(item.ID, item.Path, item.Mode, item.ModifiedAt, item.Digest, item.Edges.Blob)
	entry.libraryParentID, entry.createdAt, entry.librarySource = item.LibraryParentID, item.CreatedAt, item.LibrarySource
	entry.libraryKind = item.MediaClass
	entry.creatorID = item.CreatorID
	entry.hidden = item.LibraryHidden
	entry.ID = item.PublicID
	entry.MetaRevision = item.MetaRevision
	entry.header = item.OkfHeader
	entry.originConversationID = item.OriginConversationID
	entry.originConversationTitle = item.OriginConversationTitle
	_ = json.Unmarshal(item.Meta, &entry.Meta)
	return entry
}

func fileError(err error) error {
	switch {
	case ent.IsNotFound(err):
		return fs.ErrNotExist
	case ent.IsConstraintError(err):
		return fs.ErrExist
	default:
		return err
	}
}

// A trailing slash bounds a byte-prefix scan below the corresponding '0'.
func pathRange(column, prefix string) *sql.Predicate {
	return sql.And(sql.GTE(column, []byte(prefix)), sql.LT(column, []byte(prefix[:len(prefix)-1]+"0")))
}

func pathTree(name string) func(*sql.Selector) {
	return func(selector *sql.Selector) {
		column := selector.C(file.FieldPath)
		selector.Where(sql.Or(sql.EQ(column, []byte(name)), pathRange(column, name+"/")))
	}
}

func descendantPaths(prefix string) func(*sql.Selector) {
	return func(selector *sql.Selector) {
		selector.Where(pathRange(selector.C(file.FieldPath), prefix))
	}
}

func (s *ScopedStore) directoryChildren(ctx context.Context, client *ent.Client, account, name string) (predicate.File, error) {
	if s.kind != Space {
		if err := s.isDirectory(ctx, client, account, name); err != nil {
			return nil, err
		}
		return s.children(strings.TrimSuffix(name, "/") + "/"), nil
	}
	if name == "/" {
		return file.LibraryParentIDEQ(0), nil
	}
	dir, err := s.nodes(client, account).Where(filePath(name)).Select(file.FieldID, file.FieldMode).Only(ctx)
	if err != nil {
		return nil, fileError(err)
	}
	if !fs.FileMode(dir.Mode).IsDir() {
		return nil, fs.ErrInvalid
	}
	return file.And(file.LibraryParentIDEQ(dir.ID), descendantPaths(name+"/")), nil
}

func (s *ScopedStore) children(prefix string) func(*sql.Selector) {
	postgres := s.db.Dialect() == dialect.Postgres
	return func(selector *sql.Selector) {
		descendantPaths(prefix)(selector)
		selector.Where(sql.P(func(builder *sql.Builder) {
			column := selector.C(file.FieldPath)
			offset := len(prefix) + 1
			if postgres {
				builder.WriteString("position(").Arg([]byte("/")).WriteString(" in substr(").
					Ident(column).WriteString(", ").Arg(offset).WriteString(")) = 0")
			} else {
				builder.WriteString("instr(substr(").Ident(column).WriteString(", ").Arg(offset).
					WriteString("), ").Arg([]byte("/")).WriteString(") = 0")
			}
		}))
	}
}

func filePath(name string) func(*sql.Selector) {
	value := []byte(name)
	hash := sha256.Sum256(value)
	return func(selector *sql.Selector) {
		selector.Where(sql.EQ(selector.C(file.FieldPathHash), hash[:]))
		selector.Where(sql.EQ(selector.C(file.FieldPath), value))
	}
}

func (s *ScopedStore) nodes(client *ent.Client, account string) *ent.FileQuery {
	query := client.File.Query().Where(file.AccountIDEQ(account), file.NamespaceEQ(string(s.kind)))
	if s.kind == Space {
		query.Where(s.visibleWorkspaceNode())
	}
	return query
}

func (s *ScopedStore) visibleWorkspaceNode() predicate.File {
	if s.conversation != "" {
		return file.Or(file.LibraryHiddenEQ(false), file.OriginConversationIDEQ(s.conversation))
	}
	return file.LibraryHiddenEQ(false)
}

func (s *ScopedStore) findFile(ctx context.Context, client *ent.Client, account, name string) (fileEntry, error) {
	entries, err := s.listFiles(ctx, client, account, filePath(name), 1)
	if err != nil {
		return fileEntry{}, err
	}
	if len(entries) == 0 {
		return fileEntry{}, fs.ErrNotExist
	}
	return entries[0], nil
}

func (s *ScopedStore) listFiles(ctx context.Context, client *ent.Client, account string, filter func(*sql.Selector), limit int, order ...func(*sql.Selector)) ([]fileEntry, error) {
	query := s.nodes(client, account).Where(filter).WithBlob()
	for _, option := range order {
		query.Order(option)
	}
	if limit > 0 {
		query.Limit(limit)
	}
	files, err := query.All(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]fileEntry, 0, len(files))
	for _, item := range files {
		entries = append(entries, nodeEntry(item))
	}
	return entries, nil
}

func (s *ScopedStore) subtreeFiles(ctx context.Context, client *ent.Client, account, root string) ([]fileEntry, error) {
	var entries []fileEntry
	err := visitFilesByPath(ctx, s.nodes(client, account).Where(pathTree(root)), func(entry fileEntry) {
		entries = append(entries, entry)
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// Paths are unique in each account and scope. Use the last byte path as the
// cursor so every page has the same order on SQLite and PostgreSQL.
func visitFilesByPath(ctx context.Context, query *ent.FileQuery, visit func(fileEntry)) error {
	return visitFileRows(ctx, query.WithBlob(), fileQueryPageSize, func(row *ent.File) error {
		visit(nodeEntry(row))
		return nil
	})
}

const fileQueryPageSize = 1000

func visitFileRows(ctx context.Context, query *ent.FileQuery, pageSize int, visit func(*ent.File) error) error {
	query.Order(ent.Asc(file.FieldPath)).Limit(pageSize)
	var after []byte
	for {
		page := query.Clone()
		if after != nil {
			page.Where(file.PathGT(after))
		}
		rows, err := page.All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(rows) < pageSize {
			return nil
		}
		after = rows[len(rows)-1].Path
	}
}

// Keep Ent's bulk statements below SQLite's parameter limits.
const fileBatchSize = 100

func (s *ScopedStore) createFiles(ctx context.Context, tx *ent.Tx, account string, entries []fileEntry) error {
	ctx = store.WithoutDebugLogging(ctx)
	var chat *ent.Conversation
	if s.conversation != "" && s.kind == Space {
		var err error
		chat, err = tx.Conversation.Query().Where(conversation.IDEQ(s.conversation), conversation.AccountIDEQ(account)).Only(ctx)
		if err != nil {
			return fileError(err)
		}
	}
	for batch := range slices.Chunk(entries, fileBatchSize) {
		var newNodes, restoredNodes []*ent.FileCreate
		for _, entry := range batch {
			if s.kind.isChatOutput() {
				entry.hidden = true
			}
			if chat != nil && (chat.Temporary || !entry.Mode.IsDir()) {
				entry.originConversationID, entry.originConversationTitle = chat.ID, chat.Title
				entry.librarySource, entry.hidden = "generated", chat.Temporary
			}
			meta, err := encodeMeta(entry.Meta)
			if err != nil {
				return err
			}
			if s.kind != Space {
				entry.libraryKind = ""
			}
			builder := tx.File.Create().SetAccountID(account).SetNamespace(string(s.kind)).SetPath([]byte(entry.Path)).
				SetMode(int64(entry.Mode)).SetModifiedAt(entry.Modified.UnixMilli()).SetNillableDigest(entry.digest).
				SetMeta(meta).SetMetaRevision(entry.MetaRevision).SetOkfHeader(entry.header).
				SetOriginConversationID(entry.originConversationID).SetOriginConversationTitle(entry.originConversationTitle).
				SetLibraryHidden(entry.hidden).
				SetLibraryParentID(entry.libraryParentID).SetCreatedAt(entry.createdAt).SetLibrarySource(entry.librarySource).SetMediaClass(entry.libraryKind)
			if entry.restore && entry.ID != "" {
				builder.SetPublicID(entry.ID)
			}
			if entry.restore && entry.id > 0 {
				builder.SetID(entry.id).SetCreatorID(entry.creatorID)
				restoredNodes = append(restoredNodes, builder)
			} else {
				builder.SetCreatorID(cmp.Or(s.creatorID, account))
				newNodes = append(newNodes, builder)
			}
		}
		for _, builders := range [][]*ent.FileCreate{restoredNodes, newNodes} {
			if len(builders) == 0 {
				continue
			}
			items, err := tx.File.CreateBulk(builders...).Save(ctx)
			if err != nil {
				return fileError(err)
			}
			for _, item := range items {
				if chat != nil && item.Digest != nil {
					if err := tx.ConversationFileReference.Create().SetConversationID(chat.ID).SetNodeID(item.ID).SetSubmissionKey("").Exec(ctx); err != nil {
						return err
					}
				}
				if err := s.updateNodeIndex(ctx, tx, item, true); err != nil {
					return err
				}
				if err := s.recordChange(ctx, tx, account, "create", item, "", true); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *ScopedStore) overwriteFile(ctx context.Context, tx *ent.Tx, entry fileEntry, previousHeader string, changed bool) error {
	ctx = store.WithoutDebugLogging(ctx)
	item, err := tx.File.UpdateOneID(entry.id).SetNillableDigest(entry.digest).SetOkfHeader(entry.header).
		SetMode(int64(entry.Mode)).SetModifiedAt(entry.Modified.UnixMilli()).Save(ctx)
	if err != nil {
		return fileError(err)
	}
	if err := s.updateNodeIndex(ctx, tx, item, entry.header != previousHeader); err != nil {
		return err
	}
	return s.recordChange(ctx, tx, item.AccountID, "write", item, "", changed)
}

func (s *ScopedStore) renameFile(ctx context.Context, tx *ent.Tx, entry fileEntry) error {
	item, err := tx.File.UpdateOneID(entry.id).SetPath([]byte(entry.Path)).Save(ctx)
	if err != nil {
		return fileError(err)
	}
	if s.kind == Space && skillManifestPath(entry.oldPath) {
		if err := s.syncSkillHeader(ctx, tx, item.AccountID, entry.oldPath, "", time.Now().UnixMilli()); err != nil {
			return err
		}
	}
	if err := s.updateNodeIndex(ctx, tx, item, true); err != nil {
		return err
	}
	return s.recordChange(ctx, tx, item.AccountID, "move", item, entry.oldPath, true)
}

func (s *ScopedStore) deleteTree(ctx context.Context, tx *ent.Tx, account, name string) error {
	return s.deleteTreeMatching(ctx, tx, account, name, 0)
}

func (s *ScopedStore) deleteTreeMatching(ctx context.Context, tx *ent.Tx, account, name string, expected int) error {
	if err := s.checkProjectFolders(ctx, tx, account, name); err != nil {
		return err
	}
	root, err := s.nodes(tx.Client(), account).Where(filePath(name)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if root != nil {
		if s.kind == Space {
			if err := resetDeletedChatFolder(ctx, tx, account, root); err != nil {
				return err
			}
		}
		if err := s.recordChange(ctx, tx, account, "remove", root, "", true); err != nil {
			return err
		}
	}
	matching := pathTree(name)
	remove := tx.File.Delete().Where(file.AccountIDEQ(account), file.NamespaceEQ(string(s.kind)), matching)
	if s.kind == Space {
		remove.Where(s.visibleWorkspaceNode())
	}
	count, err := remove.Exec(ctx)
	if err == nil && expected > 0 && count != expected {
		return ErrVersionConflict
	}
	if err == nil && s.kind == Space && skillManifestPath(name) {
		return s.syncSkillHeader(ctx, tx, account, name, "", time.Now().UnixMilli())
	}
	return err
}

func fileDigests(entries []fileEntry) []string {
	var keys []string
	for _, entry := range entries {
		if entry.digest != nil {
			keys = append(keys, *entry.digest)
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (s *ScopedStore) releaseBlobs(ctx context.Context, tx *ent.Tx, keys []string, now int64) error {
	for batch := range slices.Chunk(keys, fileBatchSize) {
		if _, err := tx.Blob.Update().Where(storedblob.IDIn(batch...)).SetTouchedAt(now).Save(ctx); err != nil {
			return err
		}
	}
	return nil
}

func storageUsage(ctx context.Context, client *ent.Client, account string, now int64) (int64, error) {
	// Sum each reference even when multiple paths share the same object.
	queries := []interface {
		Scan(context.Context, any) error
	}{
		client.File.Query().Where(file.AccountIDEQ(account)).Modify(sumBlobSizes),
		client.TrashFile.Query().Where(trashfile.HasItemWith(
			trashitem.AccountIDEQ(account), trashitem.ExpiresAtGT(now))).Modify(sumBlobSizes),
	}
	var size int64
	for _, query := range queries {
		var totals []int64
		if err := query.Scan(ctx, &totals); err != nil {
			return 0, err
		}
		size += totals[0]
	}
	return size, nil
}

func sumBlobSizes(selector *sql.Selector) {
	objects := sql.Table(storedblob.Table)
	selector.Join(objects).On(selector.C(file.FieldDigest), objects.C(storedblob.FieldID))
	selector.SelectExpr(sql.ExprFunc(func(builder *sql.Builder) {
		builder.WriteString("coalesce(sum(").Ident(objects.C(storedblob.FieldSize)).WriteString("), 0)")
	}))
}
