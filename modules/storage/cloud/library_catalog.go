package blob

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/file"
	"clara/ent/cloud/librarybookmark"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/sharelink"
	"clara/ent/cloud/storagegrant"
	"clara/ent/cloud/storageterm"
	"clara/internal/selected/account/cloud/profiles"
	"clara/pkg/util/searchtext"
	"entgo.io/ent/dialect/sql"
)

type LibraryEntry struct {
	ImagePreview
	ID             string `json:"id"`
	ParentID       string `json:"parentId"`
	Kind           string `json:"kind"`
	Name           string `json:"name"`
	Title          string `json:"title,omitempty"`
	Description    string `json:"description,omitempty"`
	ImageRevision  string `json:"imageRevision,omitempty"`
	Path           string `json:"path"`
	Scope          Scope  `json:"scope"`
	Source         string `json:"source"`
	Role           string `json:"role"`
	OwnerID        string `json:"ownerId"`
	OwnerName      string `json:"ownerName"`
	CreatorID      string `json:"creatorId"`
	CreatorName    string `json:"creatorName"`
	Sharing        string `json:"sharing,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	ModifiedAt     int64  `json:"modifiedAt"`
	Size           int64  `json:"size"`
	MIME           string `json:"mime"`
	Favorite       bool   `json:"favorite"`
	Hidden         bool   `json:"hidden,omitempty"`
	CanRename      bool   `json:"canRename,omitempty"`
	CanMove        bool   `json:"canMove,omitempty"`
	CanDelete      bool   `json:"canDelete,omitempty"`
	CanCopy        bool   `json:"canCopy,omitempty"`
	CanExtract     bool   `json:"canExtract,omitempty"`
	CanRemoveShare bool   `json:"canRemoveShare,omitempty"`
	CanEditContent bool   `json:"canEditContent"`
	ShareTargetID  string `json:"shareTargetId,omitempty"`
	ShareID        string `json:"shareId,omitempty"`
	RelativePath   string `json:"relativePath,omitempty"`
	PageID         string `json:"pageId,omitempty"`
}

type LibraryFilter struct {
	ParentID, Kind, Category, Query, Owner, Source, View, Sort, Cursor string
	FoldersOnly, AttachmentsOnly                                       bool
}

type LibraryPage struct {
	Entries    []LibraryEntry `json:"entries"`
	NextCursor string         `json:"nextCursor"`
}

type libraryShare struct {
	node *ent.File
	role string
}

type libraryAccess struct {
	actor  string
	shares []libraryShare
}

func (s *Store) libraryAccess(ctx context.Context, c *ent.Client, actor string) (libraryAccess, error) {
	a := libraryAccess{actor: actor}
	grants, err := s.recipientShares(ctx, c, actor)
	if err != nil {
		return a, err
	}
	ids := make([]int64, 0, len(grants))
	roles := make(map[int64]string)
	for _, g := range grants {
		ids = append(ids, g.NodeID)
		roles[g.NodeID] = g.Role
	}
	for batch := range slices.Chunk(ids, fileBatchSize) {
		rows, err := c.File.Query().Where(file.IDIn(batch...), file.LibraryHiddenEQ(false), file.HasAccountWith(account.DisabledEQ(false))).All(ctx)
		if err != nil {
			return a, err
		}
		for _, n := range rows {
			if shareableNode(n) {
				a.shares = append(a.shares, libraryShare{n, roles[n.ID]})
			}
		}
	}
	// Prefer an ancestor when equal grants also cover the entry directly.
	slices.SortFunc(a.shares, func(x, y libraryShare) int {
		return len(x.node.Path) - len(y.node.Path)
	})
	return a, nil
}

func (a libraryAccess) filter(owner string, root bool) predicate.File {
	var scopes []predicate.File
	if owner != "shared" {
		mine := file.AccountIDEQ(a.actor)
		if root {
			mine = file.And(mine, file.LibraryParentIDEQ(0))
		}
		scopes = append(scopes, mine)
	}
	if owner != "mine" {
		for _, s := range a.shares {
			match := file.IDEQ(s.node.ID)
			if !root {
				match = file.And(file.AccountIDEQ(s.node.AccountID), file.NamespaceEQ(s.node.Namespace), pathTree(string(s.node.Path)))

			}
			scopes = append(scopes, match)
		}
	}
	if len(scopes) == 0 {
		return file.IDEQ(0)
	}
	return file.And(file.MediaClassNEQ(""), file.LibraryHiddenEQ(false), file.Or(scopes...))
}

func (a libraryAccess) base(c *ent.Client, owner string, root bool) *ent.FileQuery {
	return c.File.Query().Where(a.filter(owner, root))
}

func (s *Store) VisiblePages(ctx context.Context, c *ent.Client, actor string) (predicate.File, error) {
	a, err := s.libraryAccess(ctx, c, actor)
	if err != nil {
		return nil, err
	}
	return file.And(a.filter("", false), file.MediaClassEQ("page")), nil
}

func outgoingFolders(ctx context.Context, c *ent.Client, owner string, ids []int64) (map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var members, links []int64
	err := c.StorageGrant.Query().Where(storagegrant.OwnerIDEQ(owner), storagegrant.NodeIDIn(ids...), storagegrant.JoinedAtGT(0)).
		Unique(true).Select(storagegrant.FieldNodeID).Scan(ctx, &members)
	if err != nil {
		return nil, err
	}
	err = c.ShareLink.Query().Where(sharelink.OwnerIDEQ(owner), sharelink.NodeIDIn(ids...), sharelink.RevokedEQ(false),
		sharelink.Or(sharelink.ExpiresAtEQ(0), sharelink.ExpiresAtGT(time.Now().UnixMilli())),
		sharelink.Or(sharelink.MaxAccountsEQ(0), sql.FieldsLT(sharelink.FieldUsedAccounts, sharelink.FieldMaxAccounts))).
		Unique(true).Select(sharelink.FieldNodeID).Scan(ctx, &links)
	if err != nil {
		return nil, err
	}
	shared := make(map[int64]bool)
	for _, id := range append(members, links...) {
		shared[id] = true
	}
	return shared, nil
}

func libraryAccountNames(ctx context.Context, c *ent.Client, rows []*ent.File) (map[string]string, error) {
	names := make(map[string]string)
	for _, r := range rows {
		names[r.AccountID] = ""
		if r.CreatorID != "" {
			names[r.CreatorID] = ""
		}
	}
	for batch := range slices.Chunk(slices.Collect(maps.Keys(names)), fileBatchSize) {
		accounts, err := c.Account.Query().Where(account.IDIn(batch...)).
			Select(account.FieldID, account.FieldDisplayName, account.FieldEmail, account.FieldNostrPubkey).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, person := range accounts {
			names[person.ID] = profiles.EffectiveDisplayName(person)
		}
	}
	return names, nil
}

func (a libraryAccess) describe(ctx context.Context, c *ent.Client, rows []*ent.File) ([]LibraryEntry, error) {
	ids := make([]int64, 0, len(rows))
	parents := make(map[int64]string, len(rows))
	var folders []int64
	for _, r := range rows {
		ids = append(ids, r.ID)
		parents[r.ID] = r.PublicID
		if r.AccountID == a.actor && r.MediaClass == "folder" && shareableNode(r) {
			folders = append(folders, r.ID)
		}
	}
	names, err := libraryAccountNames(ctx, c, rows)
	if err != nil {
		return nil, err
	}
	outgoing, err := outgoingFolders(ctx, c, a.actor, folders)
	if err != nil {
		return nil, err
	}
	var missing []int64
	for _, r := range rows {
		if _, known := parents[r.LibraryParentID]; !known && r.LibraryParentID != 0 {
			parents[r.LibraryParentID] = ""
			missing = append(missing, r.LibraryParentID)
		}
	}
	for batch := range slices.Chunk(missing, fileBatchSize) {
		rows, err := c.File.Query().Where(file.IDIn(batch...)).Select(file.FieldID, file.FieldPublicID).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			parents[row.ID] = row.PublicID
		}
	}
	var favorites []int64
	err = c.LibraryBookmark.Query().Where(librarybookmark.AccountIDEQ(a.actor), librarybookmark.NodeIDIn(ids...), librarybookmark.FavoriteEQ(true)).Select(librarybookmark.FieldNodeID).Scan(ctx, &favorites)
	if err != nil {
		return nil, err
	}
	fav := make(map[int64]bool)
	for _, id := range favorites {
		fav[id] = true
	}

	result := make([]LibraryEntry, 0, len(rows))
	for _, r := range rows {
		item := LibraryEntry{
			ID: r.PublicID, ParentID: "root", Kind: r.MediaClass, Name: r.LibraryName, Path: string(r.Path),
			Scope: Scope(r.Namespace), Source: r.LibrarySource, Hidden: r.LibraryHidden, Favorite: fav[r.ID],
			OwnerID: r.AccountID, CreatorID: r.CreatorID, Role: "owner", CreatedAt: r.CreatedAt, ModifiedAt: r.ModifiedAt,
			OwnerName: names[r.AccountID], CreatorName: names[r.CreatorID],
		}
		if item.Kind == "page" {
			item.PageID = item.ID
		}
		if r.OkfHeader != "" {
			_, item.Title, item.Description, _ = documentMetadata(r.OkfHeader)
		}
		if item.Kind == "image" && r.Digest != nil {
			item.ImageRevision = *r.Digest
			if r.Edges.Blob != nil {
				item.ImagePreview = imagePreview(r.Edges.Blob.ImageMeta)
			}
		}
		if outgoing[r.ID] {
			item.Sharing = "outgoing"
		}
		if parent := parents[r.LibraryParentID]; parent != "" {
			item.ParentID = parent
		}
		if r.Edges.Blob != nil {
			item.Size = r.Edges.Blob.Size
			_, item.MIME = libraryMedia(item.Name)
		}
		if r.AccountID != a.actor {
			for _, share := range a.shares {
				if share.node.AccountID != r.AccountID || share.node.Namespace != r.Namespace || !underPath(item.Path, string(share.node.Path)) {
					continue
				}
				if item.Scope == Space && share.node.ID == r.ID {
					item.CanRemoveShare = true
					if item.Kind == "folder" {
						item.Sharing = "incoming"
					}
				}
				if item.ShareID == "" || item.Role != ShareEditor && share.role == ShareEditor {
					item.Role = share.role
					item.ShareID = share.node.PublicID
					item.RelativePath = viewPath("/", string(share.node.Path), item.Path)
				}
			}
		}
		if !item.Hidden {
			item.CanEditContent = r.Digest != nil && item.Role != "viewer" && item.Scope == Space
			if item.Role == "owner" && shareableNode(r) {
				item.ShareTargetID = item.ID
			}
		}
		result = append(result, item)
	}
	return result, nil
}

func (s *Store) LibraryEntryTx(ctx context.Context, tx *ent.Tx, actor, id string) (LibraryEntry, error) {
	return s.LibraryEntryClient(ctx, tx.Client(), actor, id)
}

func (s *Store) LibraryEntryClient(ctx context.Context, c *ent.Client, actor, id string) (LibraryEntry, error) {
	var result LibraryEntry
	if !ValidFileID(id) {
		return result, fs.ErrInvalid
	}
	a, err := s.libraryAccess(ctx, c, actor)
	if err != nil {
		return result, err
	}
	row, err := a.base(c, "", false).Where(file.PublicIDEQ(id)).WithBlob().Only(ctx)
	if err != nil {
		return result, fileError(err)
	}
	items, err := a.describe(ctx, c, []*ent.File{row})
	if err == nil {
		result = items[0]
	}
	return result, err
}

func (s *Store) LibraryEntry(ctx context.Context, actor, id string) (LibraryEntry, error) {
	var result LibraryEntry
	err := s.db.Read(ctx, func(tx *ent.Tx) error { var err error; result, err = s.LibraryEntryTx(ctx, tx, actor, id); return err })
	return result, err
}

type libraryCursor struct {
	Key      string
	Time, ID int64
	Name     string `json:",omitempty"`
}

func applyLibrarySearch(q *ent.FileQuery, query string) {
	terms := storageSearchTerms(searchtext.Normalize(query))
	title := file.LibraryNameContainsFold(query)
	if len(terms) == 0 {
		q.Where(literalMatch(query))
		return
	}
	q.Where(file.Or(title, func(sel *sql.Selector) {
		b := sql.Dialect(sel.Dialect())
		table := b.Table(storageterm.Table)
		column := table.C(storageterm.FieldNodeID)
		hits := b.Select(column).From(table).Where(matchStorageTerms(table.C(storageterm.FieldTerm), terms)).GroupBy(column).Having(sql.EQ(sql.Count(column), len(terms)))
		sel.Where(sql.In(sel.C(file.FieldID), hits))
	}))
}

func (s *Store) LibraryList(ctx context.Context, actor string, f LibraryFilter) (LibraryPage, error) {
	return s.LibraryListPage(ctx, actor, f, 0)
}

func (s *Store) LibraryListPage(ctx context.Context, actor string, f LibraryFilter, limit int) (LibraryPage, error) {
	if limit == 0 {
		limit = 50
	}
	return s.libraryList(ctx, actor, f, limit)
}

// Skill resources open in the skill editor, not as standalone library folders.
func outsideSkill(s *sql.Selector) {
	b := sql.Dialect(s.Dialect())
	parent := b.Table(file.Table).As("parent")
	ancestors := sql.WithRecursive("ancestors")
	columns := []string{parent.C(file.FieldLibraryParentID), parent.C(file.FieldMediaClass)}
	ancestors.As(b.Select(columns...).From(parent).Where(sql.ColumnsEQ(parent.C(file.FieldID), s.C(file.FieldLibraryParentID))).
		UnionAll(b.Select(columns...).From(parent).Join(ancestors).On(parent.C(file.FieldID), ancestors.C(file.FieldLibraryParentID))))
	s.Where(sql.NotExists(b.Select(ancestors.C(file.FieldMediaClass)).Prefix(ancestors).From(ancestors).
		Where(sql.EQ(ancestors.C(file.FieldMediaClass), "skill"))))
}

func (s *Store) libraryList(ctx context.Context, actor string, f LibraryFilter, size int) (LibraryPage, error) {
	res := LibraryPage{Entries: []LibraryEntry{}}
	if f.Sort == "" {
		f.Sort = "modified"
	}
	if size < 1 || size > 50 || len(f.Query) > s.Limits().SearchBytes || !slices.Contains([]string{"", "mine", "shared"}, f.Owner) ||
		!slices.Contains([]string{"", "favorites", "all"}, f.View) || !slices.Contains([]string{"modified", "natural"}, f.Sort) {
		return res, fs.ErrInvalid
	}
	var categoryKinds []string
	switch f.Category {
	case "", "all":
	case "folders":
		categoryKinds = []string{"folder"}
	case "pages":
		categoryKinds = []string{"page"}
	case "skills":
		categoryKinds = []string{"skill"}
	case "memory":
		categoryKinds = []string{"memory"}
	case "media":
		categoryKinds = []string{"image", "audio", "video"}
	case "documents":
		categoryKinds = []string{"text", "document", "page"}
	default:
		return res, fs.ErrInvalid
	}
	position := libraryCursor{}
	cursor := f.Cursor
	f.Cursor = ""
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(actor, f))))
	if cursor != "" {
		maxLength := 512
		if f.Sort == "natural" {
			// A 4096-byte filename can expand sixfold in JSON before base64 encoding.
			maxLength += base64.RawURLEncoding.EncodedLen(4096 * 6)
		}
		if len(cursor) > maxLength {
			return res, fs.ErrInvalid
		}
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(data, &position) != nil || position.Key != key || position.ID <= 0 {
			return res, fs.ErrInvalid
		}
	}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		c := tx.Client()
		a, err := s.libraryAccess(ctx, c, actor)
		if err != nil {
			return err
		}
		filtered := f.Query != "" || f.Kind != "" || len(categoryKinds) != 0 || f.Source != "" || f.Owner != "" || f.View == "favorites"
		inFolder := f.ParentID != "" && f.ParentID != "root"
		root := !filtered && !inFolder
		q := a.base(c, f.Owner, root)
		if f.Category == "folders" {
			q.Where(outsideSkill)
		}
		if f.FoldersOnly {
			q.Where(file.AccountIDEQ(actor), file.NamespaceEQ(string(Space)), file.MediaClassEQ("folder"))
		}
		if f.AttachmentsOnly {
			q.Where(
				file.MediaClassNotIn("page", "skill"),
				file.Or(file.MediaClassNEQ("folder"), file.NamespaceEQ(string(Space))),
			)
		}
		if inFolder {
			if !ValidFileID(f.ParentID) {
				return fs.ErrInvalid
			}
			q.Where(func(sel *sql.Selector) {
				b := sql.Dialect(sel.Dialect())
				t := b.Table(file.Table)
				parent := b.Select(t.C(file.FieldID)).From(t).Where(sql.EQ(t.C(file.FieldPublicID), f.ParentID))
				sel.Where(sql.In(sel.C(file.FieldLibraryParentID), parent))
			})
		}
		if len(categoryKinds) != 0 {
			q.Where(file.MediaClassIn(categoryKinds...))
		}
		if f.Kind != "" {
			q.Where(file.MediaClassEQ(f.Kind))
		}
		if f.Source != "" {
			q.Where(file.LibrarySourceEQ(f.Source))
		}
		if f.Query != "" {
			applyLibrarySearch(q, f.Query)
		}
		if f.View == "favorites" {
			q.Where(func(sel *sql.Selector) {
				b := sql.Dialect(sel.Dialect())
				t := b.Table(librarybookmark.Table)
				sel.Where(sql.In(sel.C(file.FieldID), b.Select(t.C(librarybookmark.FieldNodeID)).From(t).Where(sql.And(sql.EQ(t.C(librarybookmark.FieldAccountID), actor), sql.EQ(t.C(librarybookmark.FieldFavorite), true)))))
			})
		}
		if f.Sort == "natural" {
			q.Order(ent.Asc(file.FieldLibrarySortKey), ent.Asc(file.FieldID))
			if position.ID > 0 {
				sortKey := librarySortKey(position.Name)
				q.Where(file.Or(file.LibrarySortKeyGT(sortKey), file.And(file.LibrarySortKeyEQ(sortKey), file.IDGT(position.ID))))
			}
		} else {
			q.Order(ent.Desc(file.FieldModifiedAt), ent.Desc(file.FieldID))
			if position.ID > 0 {
				q.Where(file.Or(file.ModifiedAtLT(position.Time), file.And(file.ModifiedAtEQ(position.Time), file.IDLT(position.ID))))
			}
		}
		rows, err := q.Limit(size + 1).WithBlob().All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > size {
			rows = rows[:size]
			last := rows[size-1]
			next := libraryCursor{Key: key, Time: last.ModifiedAt, ID: last.ID}
			if f.Sort == "natural" {
				next.Name = last.LibraryName
			}
			data, _ := json.Marshal(next)
			res.NextCursor = base64.RawURLEncoding.EncodeToString(data)
		}
		res.Entries, err = a.describe(ctx, c, rows)
		return err
	})
	return res, err
}

func (s *Store) SetLibraryFavorite(ctx context.Context, actor, id string, favorite bool) error {
	return s.writeAccount(ctx, actor, false, func(tx *ent.Tx) error {
		_, err := s.LibraryEntryTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		n, err := ResolveFileID(ctx, tx.Client(), id)
		if err != nil {
			return err
		}
		if !favorite {
			_, err := tx.LibraryBookmark.Delete().Where(librarybookmark.AccountIDEQ(actor), librarybookmark.NodeIDEQ(n)).Exec(ctx)
			return err
		}
		return tx.LibraryBookmark.Create().SetAccountID(actor).SetNodeID(n).SetFavorite(true).
			OnConflictColumns(librarybookmark.FieldAccountID, librarybookmark.FieldNodeID).UpdateFavorite().Exec(ctx)
	})
}

func (s *Store) libraryViewTx(ctx context.Context, tx *ent.Tx, actor, id string) (LibraryEntry, error) {
	item, err := s.LibraryEntryTx(ctx, tx, actor, id)
	if !errors.Is(err, fs.ErrNotExist) {
		return item, err
	}
	row, err := tx.File.Query().Where(file.PublicIDEQ(id), file.AccountIDEQ(actor), file.LibraryHiddenEQ(true), file.DigestNotNil()).WithBlob().Only(ctx)
	if err != nil {
		return item, fileError(err)
	}
	items, err := (libraryAccess{actor: actor}).describe(ctx, tx.Client(), []*ent.File{row})
	if err != nil {
		return item, err
	}
	return items[0], nil
}

func (s *Store) LibraryContent(ctx context.Context, actor, id string) (DownloadContent, error) {
	var content DownloadContent
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		item, err := s.libraryViewTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		row, err := tx.File.Query().Where(file.PublicIDEQ(item.ID), file.DigestNotNil()).WithBlob().Only(ctx)
		if err != nil {
			return fileError(err)
		}
		entry := nodeEntry(row)
		content = entry.downloadContent()
		content.Path = path.Join(path.Dir(content.Path), item.Name)
		return nil
	})
	return content, err
}

type LibraryLocator struct{ ID, Path, ShareID, RelativePath, PageID string }

func (s *Store) LocateLibraryEntry(ctx context.Context, actor string, loc LibraryLocator) (LibraryEntry, error) {
	var result LibraryEntry
	if loc.PageID != "" {
		loc.ID = loc.PageID
	}
	if loc.ID != "" {
		err := s.db.Read(ctx, func(tx *ent.Tx) error {
			var err error
			result, err = s.libraryViewTx(ctx, tx, actor, loc.ID)
			return err
		})
		return result, err
	}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		c := tx.Client()
		var node *ent.File
		var err error
		switch {
		case loc.ShareID != "":
			id := loc.ShareID
			parent, err := s.LibraryEntryTx(ctx, tx, actor, id)
			if err != nil {
				return err
			}
			relative := loc.RelativePath
			if relative == "" {
				relative = "/"
			}
			clean, err := Clean(relative)
			if err != nil || clean != relative {
				return fs.ErrInvalid
			}
			node, err = c.File.Query().Where(file.NamespaceEQ(string(parent.Scope)), file.AccountIDEQ(parent.OwnerID), filePath(path.Join(parent.Path, clean))).Only(ctx)
			if err != nil {
				return fileError(err)
			}

		default:
			name, err := Clean(loc.Path)
			if err != nil {
				return err
			}
			node, err = c.File.Query().Where(file.NamespaceEQ(string(Space)), file.AccountIDEQ(actor), filePath(name)).Only(ctx)
			if err != nil {
				return fileError(err)
			}
		}
		if err != nil {
			return fileError(err)
		}
		result, err = s.LibraryEntryTx(ctx, tx, actor, node.PublicID)
		return err
	})
	return result, err
}
