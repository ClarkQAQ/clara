package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/storagechange"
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
	staged, err := stageContent(ctx, src, store.MaxUploadBytes(), store.storage)
	if err != nil {
		return "", err
	}
	defer staged.Close()
	source := staged.source()
	s.prepareImage(ctx, &source)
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
		result, err = store.replaceFileSource(ctx, tx, current.OwnerID, n, source, uploads)
		if err != nil {
			return err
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
	if item.Kind != "folder" || item.Role == "viewer" || item.Scope != Space {
		return item, fs.ErrPermission
	}
	return item, nil
}

func (s *Store) CreateLibraryNode(ctx context.Context, actor, kind, name, parentID string) (LibraryEntry, error) {
	switch kind {
	case "skill":
		return s.CreateLibrarySkill(ctx, actor, parentID, name)
	case "folder":
		return s.createLibraryFolder(ctx, actor, parentID, name, "", nil)
	case "memory":
		out, err := s.CreateLibraryMemory(ctx, actor, parentID, LibraryMemoryFields{Title: strings.TrimSuffix(name, ".md")})
		return out.Entry, err
	default:
		return LibraryEntry{}, fs.ErrInvalid
	}
}

func libraryTargetPath(class, parent, base string) string {
	target := path.Join(parent, base)
	if (class == "memory" || class == "page") && !strings.EqualFold(path.Ext(target), ".md") {
		target += ".md"
	}
	return target
}

func (s *Store) CopyLibraryNode(ctx context.Context, actor, id, parentID, name string) (LibraryEntry, error) {
	var result LibraryEntry
	base, err := LibraryName(name)
	if err != nil {
		return result, err
	}
	err = s.writeUploads(ctx, actor, func(tx *ent.Tx, uploads *[]string) error {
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
		to := libraryTargetPath(source.Kind, parent, base)
		if underPath(to, source.Path) {
			return fs.ErrInvalid
		}
		if err := s.Scope(Space).copyTree(ctx, tx, actor, source.Path, to, uploads); err != nil {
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
	}
	if !isOwner && item.ShareID == item.ID {
		return nil
	}
	if item.isZIP() {
		parent, err := s.LibraryFolder(ctx, actor, item.ParentID)
		if err != nil && !errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		item.CanExtract = err == nil && parent.OwnerID == item.OwnerID && parent.Path == path.Dir(item.Path)
	}
	item.CanMove = isOwner && item.Scope == Space
	item.CanRename, item.CanDelete = true, true
	return nil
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
	err = s.writeUploads(ctx, previous.OwnerID, func(tx *ent.Tx, uploads *[]string) error {
		item, err := s.LibraryEntryTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if item.Role != "owner" && item.Role != "editor" {
			return fs.ErrPermission
		}
		store := s.Scope(item.Scope)
		target := item.Path
		label := path.Base(target)
		if name != nil {
			component, err := LibraryName(*name)
			if err != nil {
				return err
			}
			label = path.Base(component)
		}
		parent := path.Dir(target)

		if parentID != nil {
			if item.Role != "owner" || item.Scope != Space {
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
			}
		}
		if item.Scope != Space {
			parent = path.Dir(item.Path)
		}
		target = libraryTargetPath(item.Kind, parent, label)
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
			if err := store.renameTree(ctx, tx, item.OwnerID, item.Path, target, uploads); err != nil {
				return err
			}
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
	if item.Role != "owner" && (item.Role != "editor" || item.ID == item.ShareID) {
		return fs.ErrPermission
	}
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
