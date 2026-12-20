package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/accountpreference"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storagechange"
	"clara/internal/db/ent/wikiattachment"
	"entgo.io/ent/dialect/sql"
)

// WriteLibraryContent binds authorization, the revision precondition and the mutation
// to the same file ID, including when a concurrent folder operation moves its path.
func (s *Store) WriteLibraryContent(ctx context.Context, actor, id, revision string, src io.Reader) (string, error) {
	item, err := s.LibraryEntry(ctx, actor, id)
	if err != nil {
		return "", err
	}
	if !item.CanEditContent {
		return "", fs.ErrPermission
	}
	if revision == "" {
		return "", ErrVersionConflict
	}
	store := s.Scope(item.Scope)
	limit := store.MaxUploadBytes()
	if item.Scope == Index {
		limit = store.MaxIndexDocumentBytes()
	}
	body, err := io.ReadAll(io.LimitReader(src, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(body)) > limit {
		return "", ErrTreeLimit
	}
	if item.Scope == Index {
		if err := store.validateIndexDocument(body); err != nil {
			return "", err
		}
	}
	var result string
	err = s.writeUploads(ctx, item.OwnerID, func(tx *ent.Tx, uploads *[]string) error {
		current, err := s.LibraryEntryTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if !current.CanEditContent || current.OwnerID != item.OwnerID || current.Scope != item.Scope {
			return fs.ErrPermission
		}
		n, err := store.findFile(ctx, tx.Client(), current.OwnerID, current.Path)
		if err != nil {
			return err
		}
		if n.digest == nil || *n.digest != revision {
			return ErrVersionConflict
		}
		result, err = store.replaceFileBytes(ctx, tx, current.OwnerID, n, body, uploads)
		if err != nil {
			return err
		}
		switch current.Scope {
		case Index:
			return putIndexDocument(ctx, tx, result, body)
		case Knowledge:
			media, _, _ := mime.ParseMediaType(http.DetectContentType(body))
			return tx.WikiAttachment.UpdateOneID(path.Base(current.Path)).Where(wikiattachment.PageIDEQ(current.PageID)).SetSize(int64(len(body))).SetMediaType(media).Exec(ctx)
		}
		return nil
	})
	return result, err
}

// LibraryFolder resolves a destination for a node created in the account namespace.
func (s *Store) LibraryFolder(ctx context.Context, actor, id string) (LibraryEntry, error) {
	if id == "" || id == "root" {
		return LibraryEntry{ID: "root", Path: "/", OwnerID: actor, Role: "owner", Kind: "folder", Scope: Space}, nil
	}
	item, err := s.LibraryEntry(ctx, actor, id)
	if err != nil {
		return item, err
	}
	if item.Kind != "folder" || item.Role != "owner" || item.Scope != Space {
		return item, fs.ErrPermission
	}
	return item, nil
}

// LibraryLocation binds a new library entry to an owned folder before its write transaction.
func (s *Store) LibraryLocation(ctx context.Context, actor, parentID string) (context.Context, error) {
	folder, err := s.LibraryFolder(ctx, actor, parentID)
	if err != nil {
		return nil, err
	}
	var key int64
	if folder.ID != "root" {
		key, err = ResolveFileID(ctx, s.db.Client, folder.ID)
		if err != nil {
			return nil, err
		}
	}
	return WithLibraryLocation(ctx, key), nil
}

func (s *Store) CreateLibraryNode(ctx context.Context, actor, kind, name, parentID string) (LibraryEntry, error) {
	target, err := packName(name)
	if err != nil {
		return LibraryEntry{}, err
	}
	if kind != "folder" {
		ctx, err = s.LibraryLocation(ctx, actor, parentID)
		if err != nil {
			return LibraryEntry{}, err
		}
	}
	scope := s.Scope(Space)
	switch kind {
	case string(SkillPacks), string(StickerPacks):
		p, err := s.CreatePack(ctx, actor, Scope(kind), name)
		if err != nil {
			return LibraryEntry{}, err
		}
		return s.LibraryEntry(ctx, actor, p.ID)
	case "folder":
		var root LibraryEntry
		root, err = s.LibraryFolder(ctx, actor, parentID)
		if err != nil {
			return LibraryEntry{}, err
		}
		target = path.Join(root.Path, target)
		err = scope.Mkdir(ctx, actor, target, 0755, false)
	case "memory":
		scope = s.Scope(Index)
		if !strings.EqualFold(path.Ext(target), ".md") {
			target += ".md"
		}
		err = scope.Write(ctx, actor, target, nil, 0600, false, false)
	default:
		return LibraryEntry{}, fs.ErrInvalid
	}
	if err != nil {
		return LibraryEntry{}, err
	}
	entry, err := scope.Stat(ctx, actor, target)
	if err != nil {
		return LibraryEntry{}, err
	}
	return s.LibraryEntry(ctx, actor, entry.ID)
}
func (s *Store) CopyLibraryNode(ctx context.Context, actor, id, parentID, name string) (LibraryEntry, error) {
	var result LibraryEntry
	base, err := packName(name)
	if err != nil {
		return result, err
	}
	err = s.writeAccount(ctx, actor, false, func(tx *ent.Tx) error {
		source, err := s.LibraryEntryTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if source.Role != "owner" || source.Scope != Space {
			return fs.ErrPermission
		}
		parent := "/"
		if parentID != "" && parentID != "root" {
			folder, err := s.LibraryEntryTx(ctx, tx, actor, parentID)
			if err != nil {
				return err
			}
			if folder.Role != "owner" || folder.Scope != Space || folder.Kind != "folder" {
				return fs.ErrPermission
			}
			parent = folder.Path
		}
		to := path.Join(parent, base)
		if underPath(to, source.Path) {
			return fs.ErrInvalid
		}
		if source.Kind == "folder" {
			exists, err := s.hasLibraryPackages(ctx, tx.Client(), actor, source.Path)
			if err != nil {
				return err
			}
			if exists {
				return fs.ErrInvalid
			}
		}
		if err := s.Scope(Space).copyTree(ctx, tx, actor, source.Path, to); err != nil {
			return err
		}
		n, err := s.Scope(Space).findFile(ctx, tx.Client(), actor, to)
		if err != nil {
			return err
		}
		result, err = s.LibraryEntryTx(ctx, tx, actor, n.ID)
		return err
	})
	return result, err
}
func (s *Store) LibraryActions(ctx context.Context, actor string, item *LibraryEntry) error {
	if item.Hidden || item.Role != "owner" && item.Role != "editor" {
		return nil
	}
	isOwner := item.Role == "owner"
	if item.Scope == Space && isOwner {
		item.CanCopy = true
		if item.Kind == "folder" {
			mixed, err := s.hasLibraryPackages(ctx, s.db.Client, actor, item.Path)
			if err != nil {
				return err
			}
			item.CanCopy = !mixed
		}
	}
	if item.Scope == Knowledge {
		switch item.Kind {
		case "space":
			item.CanRename, item.CanMove, item.CanDelete = isOwner, isOwner, isOwner
		case "page":
			item.CanRename, item.CanMove, item.CanDelete = true, false, true
		}
		return nil
	}
	if !isOwner && item.ShareID == item.ID {
		return nil
	}
	item.CanMove = isOwner && (item.Scope == Space || item.Kind == "memory" || item.Scope.isPack() && item.PackID == item.ID)
	item.CanRename, item.CanDelete = true, true
	return nil
}
func (s *Store) hasLibraryPackages(ctx context.Context, c *ent.Client, owner, folder string) (bool, error) {
	return c.File.Query().Where(file.AccountIDEQ(owner), file.KindNEQ(string(Space)), file.LibraryKindNEQ(""), func(sel *sql.Selector) {
		b := sql.Dialect(sel.Dialect())
		t := b.Table(file.Table)
		dirs := b.Select(t.C(file.FieldID)).From(t)
		file.And(file.AccountIDEQ(owner), file.KindEQ(string(Space)), pathTree(folder))(dirs)
		sel.Where(sql.In(sel.C(file.FieldLibraryParentID), dirs))
	}).Exist(ctx)
}
func (s *Store) UpdateLibraryNode(ctx context.Context, actor, id string, name, parentID *string) (LibraryEntry, error) {
	previous, err := s.LibraryEntry(ctx, actor, id)
	if err != nil {
		return LibraryEntry{}, err
	}
	if previous.Role != "owner" && previous.Role != "editor" {
		return LibraryEntry{}, fs.ErrPermission
	}
	if name == nil && parentID == nil {
		return previous, nil
	}
	ctx = capturePackHistory(ctx, previous.Scope, "rename")
	err = s.writeAccount(ctx, previous.OwnerID, false, func(tx *ent.Tx) error {
		item, err := s.LibraryEntryTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if item.Role != "owner" && item.Role != "editor" {
			return fs.ErrPermission
		}
		if item.Kind == "page" || item.Scope == Knowledge && item.Kind != "space" {
			return fs.ErrInvalid
		}
		store := s.Scope(item.Scope)
		target := item.Path
		label := path.Base(target)
		if name != nil {
			if item.Kind == "space" {
				return fs.ErrInvalid
			}
			component, err := packName(*name)
			if err != nil {
				return err
			}
			label = path.Base(component)
		}
		parent := path.Dir(target)
		var dest int64
		if parentID != nil {
			if item.Role != "owner" || item.Scope != Space && item.Kind != "space" && item.Kind != "memory" && item.Kind != "skill_pack" && item.Kind != "sticker_pack" {
				return fs.ErrPermission
			}
			parent = "/"
			if *parentID != "" && *parentID != "root" {
				folder, err := s.LibraryEntryTx(ctx, tx, actor, *parentID)
				if err != nil {
					return err
				}
				if folder.Scope != Space || folder.Kind != "folder" || folder.OwnerID != item.OwnerID {
					return fs.ErrInvalid
				}
				parent = folder.Path
				dest, err = ResolveFileID(ctx, tx.Client(), folder.ID)
				if err != nil {
					return err
				}
			}
		}
		if item.Scope != Space {
			parent = path.Dir(item.Path)
		}
		target = path.Join(parent, label)
		if item.Scope == Index && !strings.EqualFold(path.Ext(target), ".md") {
			target += ".md"
		}
		if target != item.Path {
			if _, err := store.mutableTree(target); err != nil {
				return err
			}
			if underPath(target, item.Path) {
				return fs.ErrInvalid
			}
			if item.Role != "owner" {
				grant, err := s.LibraryEntryTx(ctx, tx, actor, item.ShareID)
				if err != nil {
					return err
				}
				if grant.ID == item.ID || !underPath(target, grant.Path) {
					return fs.ErrPermission
				}
			}
			if err := store.checkMissing(ctx, tx.Client(), item.OwnerID, target); err != nil {
				return err
			}
			if err := store.renameTree(ctx, tx, item.OwnerID, item.Path, target); err != nil {
				return err
			}
		}
		if parentID != nil && item.Scope != Space {
			return tx.File.Update().Where(file.PublicIDEQ(item.ID)).SetLibraryParentID(dest).Exec(ctx)
		}
		return nil
	})
	if err != nil {
		return LibraryEntry{}, err
	}
	return s.LibraryEntry(ctx, actor, id)
}
func (s *Store) RemoveLibraryNode(ctx context.Context, actor, id string) error {
	item, err := s.LibraryEntry(ctx, actor, id)
	if err != nil {
		return err
	}
	if item.Scope == Knowledge {
		return fs.ErrInvalid
	}
	if item.Role != "owner" && (item.Role != "editor" || item.ID == item.ShareID) {
		return fs.ErrPermission
	}
	ctx = context.WithValue(capturePackHistory(ctx, item.Scope, "remove"), libraryRecycleKey{}, true)
	return s.writeAccount(ctx, item.OwnerID, false, func(tx *ent.Tx) error {
		item, err := s.LibraryEntryTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if item.Role != "owner" && (item.Role != "editor" || item.ID == item.ShareID) {
			return fs.ErrPermission
		}
		store := s.Scope(item.Scope)
		if _, err := store.mutableTree(item.Path); err != nil {
			return err
		}
		entry, err := store.stat(ctx, tx.Client(), item.OwnerID, item.Path)
		if err != nil {
			return err
		}
		return store.removeTree(ctx, tx, item.OwnerID, entry)
	})
}

type LibraryNotification struct {
	ID        string `json:"id"`
	EntryID   string `json:"entryId"`
	Title     string `json:"title"`
	CreatedAt int64  `json:"createdAt"`
	Read      bool   `json:"read"`
}

func (s *Store) LibraryNotifications(ctx context.Context, actor string, mark bool) ([]LibraryNotification, error) {
	out := []LibraryNotification{}
	run := func(tx *ent.Tx) error {
		rows, err := tx.StorageChange.Query().Where(storagechange.AccountIDEQ(actor), storagechange.ScopeEQ(shareActivity)).Order(ent.Desc(storagechange.FieldID)).Limit(50).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		if mark {
			return tx.AccountPreference.Create().SetAccountID(actor).SetLibraryNotificationsRead(rows[0].ID).OnConflictColumns(accountpreference.FieldAccountID).UpdateLibraryNotificationsRead().Exec(ctx)
		}
		pref, err := tx.AccountPreference.Query().Where(accountpreference.AccountIDEQ(actor)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		for _, row := range rows {
			n := LibraryNotification{ID: strconv.FormatInt(row.ID, 10), CreatedAt: row.CreatedAt, Read: pref != nil && pref.LibraryNotificationsRead >= row.ID}
			item, err := s.LibraryEntryTx(ctx, tx, actor, row.PublicID)
			if err == nil {
				n.Title, n.EntryID = item.Name, item.ID
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			out = append(out, n)
		}
		return nil
	}
	if mark {
		return out, s.writeAccount(ctx, actor, false, run)
	}
	err := s.db.Read(ctx, run)
	return out, err
}

// RefreshKnowledgeNode updates a catalog projection after its domain metadata is committed in the transaction.
func (s *Store) RefreshKnowledgeNode(ctx context.Context, tx *ent.Tx, physical string) error {
	node, err := tx.File.Query().Where(file.KindEQ(string(Knowledge)), filePath(physical)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.Scope(Knowledge).updateNodeIndex(ctx, tx, node, false)
}
