package blob

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"clara/internal/db/ent"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/specialfile"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/trashitem"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikispace"
	"entgo.io/ent/dialect/sql"
)

const adminPageSize = 50

type AdminFilter struct {
	Prefix, Sort, Cursor string
	Referenced           *bool
	Ascending            bool
}

type AdminObject struct {
	Digest, Name, MIME                               string
	Size, CreatedAt, TouchedAt, Accounts, References int64
}

type objectCursor struct {
	Value  int64
	Digest string
}

func encodeAdminCursor(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeAdminCursor(cursor string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || json.Unmarshal(raw, v) != nil {
		return fs.ErrInvalid
	}
	return nil
}

func unreferencedObject() predicate.Blob {
	return storedblob.And(storedblob.Not(storedblob.HasFiles()), storedblob.Not(storedblob.HasSpecialFiles()), storedblob.Not(storedblob.HasTrashFiles()))
}

func (s *Store) AdminList(ctx context.Context, filter AdminFilter) ([]AdminObject, string, error) {
	var cursor objectCursor
	if filter.Cursor != "" && (decodeAdminCursor(filter.Cursor, &cursor) != nil || cursor.Digest == "" || cursor.Value < 0) {
		return nil, "", fs.ErrInvalid
	}
	field := filter.Sort
	switch field {
	case storedblob.FieldTouchedAt, storedblob.FieldCreatedAt, storedblob.FieldSize:
	default:
		return nil, "", fs.ErrInvalid
	}
	order, after := ent.Desc, sql.FieldLT
	if filter.Ascending {
		order, after = ent.Asc, sql.FieldGT
	}
	var result []AdminObject
	var next string
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		q := tx.Blob.Query()
		if term := strings.ToLower(strings.TrimSpace(filter.Prefix)); term != "" {
			q.Where(sql.FieldHasPrefix(storedblob.FieldID, term))
		}
		if filter.Referenced != nil {
			p := unreferencedObject()
			if *filter.Referenced {
				p = storedblob.Not(p)
			}
			q.Where(p)
		}
		// Read unknown creation dates in a separate range so both orders use the index.
		unknownLast := filter.Ascending && field == storedblob.FieldCreatedAt
		var rows []*ent.Blob
		if !unknownLast || cursor.Digest == "" || cursor.Value != 0 {
			page := q.Clone().Order(order(field, storedblob.FieldID)).Limit(adminPageSize + 1)
			if unknownLast {
				page.Where(storedblob.CreatedAtGT(0))
			}
			if cursor.Digest != "" {
				page.Where(storedblob.Or(after(field, cursor.Value), storedblob.And(sql.FieldEQ(field, cursor.Value), after(storedblob.FieldID, cursor.Digest))))
			}
			var err error
			rows, err = page.All(ctx)
			if err != nil {
				return err
			}
		}
		if unknownLast && len(rows) <= adminPageSize {
			if cursor.Value == 0 && cursor.Digest != "" {
				q.Where(storedblob.IDGT(cursor.Digest))
			}
			unknown, err := q.Where(storedblob.CreatedAtEQ(0)).Order(ent.Asc(storedblob.FieldID)).Limit(adminPageSize + 1 - len(rows)).All(ctx)
			if err != nil {
				return err
			}
			rows = append(rows, unknown...)
		}
		if len(rows) > adminPageSize {
			rows = rows[:adminPageSize]
			last := rows[adminPageSize-1]
			value := last.TouchedAt
			switch field {
			case storedblob.FieldCreatedAt:
				value = last.CreatedAt
			case storedblob.FieldSize:
				value = last.Size
			}
			next = encodeAdminCursor(objectCursor{value, last.ID})
		}
		keys := make([]string, 0, len(rows))
		for _, row := range rows {
			keys = append(keys, row.ID)
		}
		summary, err := referenceSummary(ctx, tx, keys)
		if err != nil {
			return err
		}
		for _, row := range rows {
			ref := summary[row.ID]
			result = append(result, AdminObject{
				Digest: row.ID, Name: ref.filename(), MIME: ref.mimeType(), Size: row.Size,
				CreatedAt: row.CreatedAt, TouchedAt: row.TouchedAt, Accounts: ref.Accounts, References: ref.RefCount,
			})
		}
		return nil
	})
	return result, next, err
}

// Keep the union limited to the requested digests before applying window functions.
func referenceRows(dialect string, keys []string) *sql.Selector {
	d := sql.Dialect(dialect)
	active := d.SelectExpr(sql.Raw("0 AS source, id, digest, account_id, kind, path, library_name")).From(d.Table(file.Table))
	special := d.SelectExpr(sql.Raw("1 AS source, id, digest, account_id, kind, path, '' AS library_name")).From(d.Table(specialfile.Table))
	t, item := d.Table(trashfile.Table).As("t"), d.Table(trashitem.Table).As("i")
	trash := d.SelectExpr(sql.Raw("2 AS source, t.id, t.digest, i.account_id, t.kind, t.path, '' AS library_name")).From(t).Join(item).On(t.C(trashfile.FieldItemID), item.C(trashitem.FieldID))
	for _, query := range []*sql.Selector{active, special, trash} {
		sql.FieldIn(storedblob.FieldID, keys...)(query)
	}
	return active.UnionAll(special).UnionAll(trash).As("refs")
}

type referenceInfo struct {
	Digest      string
	Path        []byte
	LibraryName string `sql:"library_name"`
	Accounts    int64
	RefCount    int64 `sql:"ref_count"`
}

func (r referenceInfo) filename() string {
	if r.LibraryName != "" {
		return r.LibraryName
	}
	if len(r.Path) == 0 {
		return ""
	}
	return strings.ToValidUTF8(path.Base(string(r.Path)), "�")
}

func (r referenceInfo) mimeType() string {
	// Library titles can hide the extension of the underlying document.
	for _, name := range []string{string(r.Path), r.LibraryName} {
		switch strings.ToLower(path.Ext(name)) {
		case "":
			continue
		case ".md", ".markdown":
			return "text/markdown"
		}
		if _, media := libraryMedia(name); media != "" && media != "application/octet-stream" {
			return media
		}
	}
	return ""
}

func referenceSummary(ctx context.Context, tx *ent.Tx, keys []string) (map[string]referenceInfo, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var rows []referenceInfo
	err := tx.Blob.Query().Modify(func(s *sql.Selector) {
		d := sql.Dialect(s.Dialect())
		samples := d.SelectExpr(sql.Raw(`digest, account_id,
			FIRST_VALUE(path) OVER (PARTITION BY digest ORDER BY source, id) AS path,
			FIRST_VALUE(library_name) OVER (PARTITION BY digest ORDER BY source, id) AS library_name`)).
			From(referenceRows(s.Dialect(), keys)).As("samples")
		s.From(samples).SelectExpr(sql.Raw("digest, path, library_name, COUNT(*) AS ref_count, COUNT(DISTINCT account_id) AS accounts")).GroupBy("digest", "path", "library_name")
	}).Scan(ctx, &rows)
	result := make(map[string]referenceInfo, len(rows))
	for _, r := range rows {
		result[r.Digest] = r
	}
	return result, err
}

type AdminReference struct {
	AccountID string `sql:"account_id"`
	Source    int
	ID        int64
	Kind      string
	Path      []byte
	Total     int64
	Trashed   bool
}

func (s *Store) AdminReferences(ctx context.Context, digest, cursor string) ([]AdminReference, string, error) {
	var after struct {
		Owner  string
		Source int
		ID     int64
	}
	if cursor != "" && (decodeAdminCursor(cursor, &after) != nil || after.Owner == "") {
		return nil, "", fs.ErrInvalid
	}
	var rows []AdminReference
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		if _, err := tx.Blob.Get(ctx, digest); err != nil {
			return err
		}
		err := tx.Blob.Query().Modify(func(s *sql.Selector) {
			d := sql.Dialect(s.Dialect())
			grouped := d.SelectExpr(sql.Raw("account_id, source, id, kind, path, source = 2 AS trashed, COUNT(*) OVER (PARTITION BY account_id) AS total")).
				From(referenceRows(s.Dialect(), []string{digest})).As("grouped_refs")
			s.From(grouped).Select("*").OrderBy("account_id", "source", "id").Limit(adminPageSize + 1)
			if cursor != "" {
				s.Where(sql.Or(sql.GT("account_id", after.Owner), sql.And(sql.EQ("account_id", after.Owner),
					sql.Or(sql.GT("source", after.Source), sql.And(sql.EQ("source", after.Source), sql.GT("id", after.ID))))))
			}
		}).Scan(ctx, &rows)
		if err != nil {
			return err
		}
		return markWikiTrash(ctx, tx, rows)
	})
	var next string
	if len(rows) > adminPageSize {
		rows = rows[:adminPageSize]
		last := rows[adminPageSize-1]
		after.Owner, after.Source, after.ID = last.AccountID, last.Source, last.ID
		next = encodeAdminCursor(after)
	}
	return rows, next, err
}

// Trashed spaces and pages still own their files in the live namespace.
func markWikiTrash(ctx context.Context, tx *ent.Tx, rows []AdminReference) error {
	var spaces, pages []string
	for _, r := range rows {
		if Scope(r.Kind) == Knowledge {
			space, page, _ := wikiDocument(string(r.Path))
			spaces = append(spaces, space)
			if page != "" {
				pages = append(pages, page)
			}
		}
	}
	if len(spaces) == 0 {
		return nil
	}
	deletedSpaces, err := tx.WikiSpace.Query().Where(wikispace.IDIn(spaces...), wikispace.DeletedAtGT(0)).IDs(ctx)
	if err != nil {
		return err
	}
	deletedPages, err := tx.WikiPage.Query().Where(wikipage.IDIn(pages...), wikipage.DeletedAtGT(0)).IDs(ctx)
	if err != nil {
		return err
	}
	for i, r := range rows {
		if Scope(r.Kind) == Knowledge {
			space, page, _ := wikiDocument(string(r.Path))
			rows[i].Trashed = r.Trashed || slices.Contains(deletedSpaces, space) || slices.Contains(deletedPages, page)
		}
	}
	return nil
}

func (s *Store) AdminContent(ctx context.Context, digest, name string) (DownloadContent, error) {
	if _, err := contentDigest(digest); err != nil {
		return DownloadContent{}, fs.ErrInvalid
	}
	var result DownloadContent
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		row, err := tx.Blob.Get(ctx, digest)
		if err != nil {
			return err
		}
		if name == "" {
			var names []referenceInfo
			err = tx.Blob.Query().Modify(func(s *sql.Selector) {
				s.From(referenceRows(s.Dialect(), []string{digest})).Select("path", "library_name").OrderBy("source", "id").Limit(1)
			}).Scan(ctx, &names)
			if err != nil {
				return err
			}
			name = digest
			if len(names) > 0 {
				name = names[0].filename()
			}
		}
		result = DownloadContent{Entry: Entry{Path: name, Size: row.Size, Modified: time.UnixMilli(row.TouchedAt)}, Revision: digest, checksum: uint32(row.Checksum), Sensitive: true}
		return nil
	})
	return result, err
}
