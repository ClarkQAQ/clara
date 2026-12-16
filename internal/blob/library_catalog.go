package blob

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/librarybookmark"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/storageterm"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikispace"
	"clara/internal/searchtext"
	"entgo.io/ent/dialect/sql"
)

type LibraryEntry struct {
	ID             string `json:"id"`
	ParentID       string `json:"parentId"`
	Kind           string `json:"kind"`
	Name           string `json:"name"`
	Title          string `json:"title,omitempty"`
	Path           string `json:"path"`
	Scope          Scope  `json:"scope"`
	Source         string `json:"source"`
	Role           string `json:"role"`
	OwnerID        string `json:"ownerId"`
	OwnerName      string `json:"ownerName"`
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
	CanRemoveShare bool   `json:"canRemoveShare,omitempty"`
	CanEditContent bool   `json:"canEditContent"`
	ShareTargetID  string `json:"shareTargetId,omitempty"`
	PackID         string `json:"packId,omitempty"`
	ShareID        string `json:"shareId,omitempty"`
	RelativePath   string `json:"relativePath,omitempty"`
	SpaceID        string `json:"spaceId,omitempty"`
	PageID         string `json:"pageId,omitempty"`
}
type LibraryFilter struct {
	ParentID, Kind, Category, Query, Owner, Source, View, Cursor string
	FoldersOnly, AttachmentsOnly                                 bool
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
			if shareableNode(n, true) {
				a.shares = append(a.shares, libraryShare{n, roles[n.ID]})
			}
		}
	}
	return a, nil
}
func (a libraryAccess) base(c *ent.Client, owner string, root bool) *ent.FileQuery {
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
				match = file.And(file.AccountIDEQ(s.node.AccountID), file.KindEQ(s.node.Kind), pathTree(string(s.node.Path)))
				if Scope(s.node.Kind) == Space {
					match = file.And(match, func(sel *sql.Selector) { sel.Where(shareableFilePathCondition(sel.C(file.FieldPath))) })
				}
			}
			scopes = append(scopes, match)
		}
	}
	q := c.File.Query().Where(file.LibraryKindNEQ(""), file.LibraryHiddenEQ(false))
	if len(scopes) == 0 {
		return q.Where(file.IDEQ(0))
	}
	q.Where(file.Or(scopes...))
	q.Where(func(sel *sql.Selector) {
		b := sql.Dialect(sel.Dialect())
		sp := b.Table(wikispace.Table)
		pg := b.Table(wikipage.Table)
		spaceID, pageID := sel.C(file.FieldLibrarySpaceID), sel.C(file.FieldLibraryPageID)
		activeSpace := b.Select(sp.C(wikispace.FieldID)).From(sp).Where(sql.And(
			sql.ColumnsEQ(sp.C(wikispace.FieldID), spaceID), sql.EQ(sp.C(wikispace.FieldDeletedAt), 0),
		))
		activePage := b.Select(pg.C(wikipage.FieldID)).From(pg).Where(sql.And(
			sql.ColumnsEQ(pg.C(wikipage.FieldID), pageID), sql.EQ(pg.C(wikipage.FieldDeletedAt), 0),
		))
		sel.Where(sql.Or(sql.EQ(spaceID, ""), sql.Exists(activeSpace)))
		sel.Where(sql.Or(sql.EQ(pageID, ""), sql.Exists(activePage)))
	})
	return q
}
func (a libraryAccess) describe(ctx context.Context, c *ent.Client, rows []*ent.File) ([]LibraryEntry, error) {
	ids := make([]int64, 0, len(rows))
	parents := make(map[int64]string, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
		parents[r.ID] = r.PublicID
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
	err := c.LibraryBookmark.Query().Where(librarybookmark.AccountIDEQ(a.actor), librarybookmark.NodeIDIn(ids...), librarybookmark.FavoriteEQ(true)).Select(librarybookmark.FieldNodeID).Scan(ctx, &favorites)
	if err != nil {
		return nil, err
	}
	fav := make(map[int64]bool)
	for _, id := range favorites {
		fav[id] = true
	}
	packs := make(map[string]string)
	result := make([]LibraryEntry, 0, len(rows))
	for _, r := range rows {
		item := LibraryEntry{Hidden: r.LibraryHidden, ID: r.PublicID, ParentID: "root", Kind: r.LibraryKind, Name: r.LibraryName, Path: string(r.Path), Scope: Scope(r.Kind), Source: r.LibrarySource, OwnerID: r.AccountID, Role: "owner", CreatedAt: r.CreatedAt, ModifiedAt: r.ModifiedAt, Favorite: fav[r.ID], SpaceID: r.LibrarySpaceID, PageID: r.LibraryPageID}
		if item.Scope == Index {
			_, item.Title, _, _ = documentMetadata(r.SearchText)
		}
		if r.Edges.Account != nil {
			if item.Scope == Space && r.AccountID != a.actor {
				item.OwnerName = sharedFileOwnerName(r.Edges.Account)
			} else {
				item.OwnerName = packOwnerName(r.Edges.Account)
			}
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
				if share.node.AccountID != r.AccountID || share.node.Kind != r.Kind || !underPath(item.Path, string(share.node.Path)) {
					continue
				}
				if item.Scope == Space && share.node.ID == r.ID {
					item.CanRemoveShare = true
				}
				if item.ShareID == "" || share.role == "editor" {
					item.Role = share.role
					item.ShareID = share.node.PublicID
					item.RelativePath = viewPath("/", string(share.node.Path), item.Path)
				}
			}
		}
		if item.Scope.isPack() {
			root := packRoot(item.Path)
			key := item.OwnerID + "\x00" + string(item.Scope) + root
			if root == item.Path {
				packs[key] = item.ID
			}
			if packs[key] == "" {
				id, err := c.File.Query().Where(file.AccountIDEQ(item.OwnerID), file.KindEQ(r.Kind), filePath(root)).Select(file.FieldPublicID).String(ctx)
				if err != nil {
					return nil, fileError(err)
				}
				packs[key] = id
			}
			item.PackID = packs[key]
			item.RelativePath = viewPath("/", root, item.Path)
		}
		if !item.Hidden {
			item.CanEditContent = r.Digest != nil && item.Role != "viewer" && (item.Scope == Space || item.Scope == Index || item.Scope == Knowledge && item.Kind != "page")
			if item.Role == "owner" {
				switch {
				case item.Scope == Knowledge:
					item.ShareTargetID = item.SpaceID
				case item.Scope.isPack():
					item.ShareTargetID = item.PackID
				case shareableNode(r, false):
					item.ShareTargetID = item.ID
				}
			}
		}
		result = append(result, item)
	}
	return result, nil
}
func libraryNodeQuery(q *ent.FileQuery) *ent.FileQuery {
	return q.WithAccount(func(q *ent.AccountQuery) { q.Select(account.FieldID, account.FieldDisplayName, account.FieldEmail) }).WithBlob()
}
func (s *Store) LibraryEntryTx(ctx context.Context, tx *ent.Tx, actor, id string) (LibraryEntry, error) {
	var result LibraryEntry
	if !ValidFileID(id) {
		return result, fs.ErrInvalid
	}
	a, err := s.libraryAccess(ctx, tx.Client(), actor)
	if err != nil {
		return result, err
	}
	row, err := libraryNodeQuery(a.base(tx.Client(), "", false).Where(file.PublicIDEQ(id))).Only(ctx)
	if err != nil {
		return result, fileError(err)
	}
	items, err := a.describe(ctx, tx.Client(), []*ent.File{row})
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
	OpenedAt int64 `json:",omitempty"`
	Favorite int64 `json:",omitempty"`
}

const (
	recommendationOpenedAt = "recommendation_opened_at"
	recommendationFavorite = "recommendation_favorite"
)

func orderLibraryRecommendations(sel *sql.Selector, actor string, position libraryCursor) {
	bookmark := sql.Dialect(sel.Dialect()).Table(librarybookmark.Table)
	modifiedAt, id := sel.C(file.FieldModifiedAt), sel.C(file.FieldID)
	sel.LeftJoin(bookmark).OnP(sql.And(sql.ColumnsEQ(bookmark.C(librarybookmark.FieldNodeID), id), sql.EQ(bookmark.C(librarybookmark.FieldAccountID), actor)))
	openedAt := sql.Expr(fmt.Sprintf("COALESCE(%s, 0)", bookmark.C(librarybookmark.FieldOpenedAt)))
	favorite := sql.Expr(fmt.Sprintf("CASE WHEN %s THEN CAST(1 AS BIGINT) ELSE CAST(0 AS BIGINT) END", bookmark.C(librarybookmark.FieldFavorite)))
	sel.AppendSelectExprAs(openedAt, recommendationOpenedAt).AppendSelectExprAs(favorite, recommendationFavorite)
	sel.OrderBy(sql.Desc(recommendationOpenedAt), sql.Desc(recommendationFavorite), sql.Desc(modifiedAt), sql.Desc(id))
	if position.ID > 0 {
		sel.Where(sql.P(func(b *sql.Builder) {
			b.WriteByte('(').Join(openedAt).Comma().Join(favorite).Comma().Ident(modifiedAt).Comma().Ident(id)
			b.WriteString(") < (").Arg(position.OpenedAt).Comma().Arg(position.Favorite).Comma().Arg(position.Time).Comma().Arg(position.ID).WriteByte(')')
		}))
	}
}

func recommendationValue(row *ent.File, field string) (int64, error) {
	value, err := row.Value(field)
	if err != nil {
		return 0, err
	}
	rank, ok := value.(int64)
	if !ok {
		return 0, fmt.Errorf("unexpected recommendation value %s of type %T", field, value)
	}
	return rank, nil
}

func applyLibrarySearch(q *ent.FileQuery, query string) {
	var terms []string
	searchtext.Visit(searchtext.Normalize(query), searchtext.CJKIsolated, func(term string) {
		if len(term) <= 128 && !slices.Contains(terms, term) {
			terms = append(terms, term)
		}
	})
	title := file.LibraryNameContainsFold(query)
	if len(terms) == 0 {
		q.Where(title)
		return
	}
	q.Where(file.Or(title, func(sel *sql.Selector) {
		b := sql.Dialect(sel.Dialect())
		table := b.Table(storageterm.Table)
		column := table.C(storageterm.FieldNodeID)
		values := make([]any, len(terms))
		for i, t := range terms {
			values[i] = t
		}
		hits := b.Select(column).From(table).Where(sql.In(table.C(storageterm.FieldTerm), values...)).GroupBy(column).Having(sql.EQ(sql.Count(column), len(terms)))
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
	return s.libraryList(ctx, actor, f, "", limit)
}

func (s *Store) SearchLibrarySpaces(ctx context.Context, actor, spaceID, query, cursor string, limit int) (LibraryPage, error) {
	if strings.TrimSpace(query) == "" {
		return LibraryPage{}, fs.ErrInvalid
	}
	return s.libraryList(ctx, actor, LibraryFilter{Kind: "space", Query: query, Cursor: cursor}, spaceID, limit)
}

func (s *Store) libraryList(ctx context.Context, actor string, f LibraryFilter, spaceID string, size int) (LibraryPage, error) {
	res := LibraryPage{Entries: []LibraryEntry{}}
	if size < 1 || size > 50 || !slices.Contains([]string{"", "mine", "shared"}, f.Owner) || !slices.Contains([]string{"", "recommended", "favorites", "all"}, f.View) || len(f.Query) > 512 {
		return res, fs.ErrInvalid
	}
	var categoryKinds []string
	switch f.Category {
	case "", "all":
	case "spaces":
		categoryKinds = []string{"space"}
	case "skills":
		categoryKinds = []string{"skill_pack"}
		if f.Query != "" {
			categoryKinds = append(categoryKinds, "skill")
		}
	case "stickers":
		categoryKinds = []string{"sticker_pack"}
		if f.Query != "" {
			categoryKinds = append(categoryKinds, "sticker")
		}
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
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(actor, f, spaceID))))
	if cursor != "" {
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if len(cursor) > 512 || err != nil || json.Unmarshal(data, &position) != nil || position.Key != key || position.ID <= 0 {
			return res, fs.ErrInvalid
		}
	}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		c := tx.Client()
		a, err := s.libraryAccess(ctx, c, actor)
		if err != nil {
			return err
		}
		filtered := f.Query != "" || f.Kind != "" || len(categoryKinds) != 0 || f.Source != "" || f.Owner != "" || f.View == "favorites" || f.View == "recommended"
		inFolder := f.ParentID != "" && f.ParentID != "root"
		root := !filtered && !inFolder
		q := a.base(c, f.Owner, root)
		if spaceID != "" {
			q.Where(file.LibrarySpaceIDEQ(spaceID))
		}
		if f.FoldersOnly {
			q.Where(file.AccountIDEQ(actor), file.KindEQ(string(Space)), file.LibraryKindEQ("folder"))
		}
		if f.AttachmentsOnly {
			q.Where(
				file.LibraryKindNotIn("space", "page", "skill", "skill_pack", "sticker_pack"),
				file.Or(file.LibraryKindNEQ("folder"), file.KindEQ(string(Space))),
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
			q.Where(file.LibraryKindIn(categoryKinds...))
		} else if f.Category == "all" {
			kinds := []string{"skill_pack", "sticker_pack"}
			if f.Query != "" {
				kinds = append(kinds, "skill", "sticker")
			}
			q.Where(file.Or(file.KindNotIn(string(SkillPacks), string(StickerPacks)), file.LibraryKindIn(kinds...)))
		}
		if f.Kind != "" {
			if f.Kind == "image" {
				q.Where(file.LibraryKindIn("image", "sticker"))
			} else {
				q.Where(file.LibraryKindEQ(f.Kind))
			}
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
		// Recent openings and favorites take priority on the recommendation shelf.
		if f.View == "recommended" {
			q.Modify(func(sel *sql.Selector) {
				orderLibraryRecommendations(sel, actor, position)
			})
		} else {
			q.Order(ent.Desc(file.FieldModifiedAt), ent.Desc(file.FieldID))
			if position.ID > 0 {
				q.Where(file.Or(file.ModifiedAtLT(position.Time), file.And(file.ModifiedAtEQ(position.Time), file.IDLT(position.ID))))
			}
		}
		rows, err := libraryNodeQuery(q.Limit(size + 1)).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > size {
			rows = rows[:size]
			last := rows[size-1]
			next := libraryCursor{Key: key, Time: last.ModifiedAt, ID: last.ID}
			if f.View == "recommended" {
				next.OpenedAt, err = recommendationValue(last, recommendationOpenedAt)
				if err != nil {
					return err
				}
				next.Favorite, err = recommendationValue(last, recommendationFavorite)
				if err != nil {
					return err
				}
			}
			data, _ := json.Marshal(next)
			res.NextCursor = base64.RawURLEncoding.EncodeToString(data)
		}
		res.Entries, err = a.describe(ctx, c, rows)
		return err
	})
	return res, err
}
func (s *Store) LibraryMark(ctx context.Context, actor, id string, favorite *bool) error {
	return s.writeAccount(ctx, actor, false, func(tx *ent.Tx) error {
		_, err := s.LibraryEntryTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		n, err := ResolveFileID(ctx, tx.Client(), id)
		if err != nil {
			return err
		}
		builder := tx.LibraryBookmark.Create().SetAccountID(actor).SetNodeID(n)
		if favorite != nil {
			return builder.SetFavorite(*favorite).OnConflictColumns(librarybookmark.FieldAccountID, librarybookmark.FieldNodeID).UpdateFavorite().Exec(ctx)
		}
		return builder.SetOpenedAt(time.Now().UnixMilli()).OnConflictColumns(librarybookmark.FieldAccountID, librarybookmark.FieldNodeID).UpdateOpenedAt().Exec(ctx)
	})
}
func (s *Store) libraryViewTx(ctx context.Context, tx *ent.Tx, actor, id string) (LibraryEntry, error) {
	item, err := s.LibraryEntryTx(ctx, tx, actor, id)
	if !errors.Is(err, fs.ErrNotExist) {
		return item, err
	}
	row, err := libraryNodeQuery(tx.File.Query().Where(file.PublicIDEQ(id), file.AccountIDEQ(actor), file.LibraryHiddenEQ(true), file.DigestNotNil())).Only(ctx)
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
		content = DownloadContent{Entry: entry.Entry, Revision: *entry.digest, checksum: entry.checksum}
		content.Path = path.Join(path.Dir(content.Path), item.Name)
		return nil
	})
	return content, err
}

type LibraryLocator struct{ ID, Path, ShareID, PackID, RelativePath, SpaceID, PageID, AttachmentID string }

func (s *Store) LocateLibraryEntry(ctx context.Context, actor string, loc LibraryLocator) (LibraryEntry, error) {
	var result LibraryEntry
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
		case loc.PackID != "" || loc.ShareID != "":
			id := loc.PackID
			if id == "" {
				id = loc.ShareID
			}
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
			node, err = c.File.Query().Where(file.KindEQ(string(parent.Scope)), file.AccountIDEQ(parent.OwnerID), filePath(path.Join(parent.Path, clean))).Only(ctx)
			if err != nil {
				return fileError(err)
			}
		case loc.SpaceID != "":
			name := path.Join("/", loc.SpaceID)
			for _, part := range []string{loc.SpaceID, loc.PageID, loc.AttachmentID} {
				if part != "" && (path.Base(part) != part || part == ".." || part == ".") {
					return fs.ErrInvalid
				}
			}
			if loc.PageID != "" {
				name = path.Join(name, "pages", loc.PageID)
				if loc.AttachmentID != "" {
					name = path.Join(name, "attachments", loc.AttachmentID)
				} else {
					name = path.Join(name, "page.md")
				}
			}
			node, err = c.File.Query().Where(file.KindEQ(string(Knowledge)), filePath(name)).Only(ctx)
		default:
			name, err := Clean(loc.Path)
			if err != nil {
				return err
			}
			node, err = c.File.Query().Where(file.KindEQ(string(Space)), file.AccountIDEQ(actor), filePath(name)).Only(ctx)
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
