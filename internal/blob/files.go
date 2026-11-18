package blob

import (
	"context"
	"crypto/sha256"
	"io/fs"
	"slices"
	"time"

	"clara-cloud/ent"
	storedblob "clara-cloud/ent/blob"
	"clara-cloud/ent/file"
	"clara-cloud/ent/indexdocument"
	"clara-cloud/ent/specialfile"
	"clara-cloud/ent/trashfile"
	"clara-cloud/ent/trashitem"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
)

type fileEntry struct {
	Entry
	id       int64
	digest   *string
	checksum uint32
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
	}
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

func (s *ScopedStore) specialFiles(client *ent.Client, account string) *ent.SpecialFileQuery {
	return client.SpecialFile.Query().Where(specialfile.AccountIDEQ(account), specialfile.KindEQ(string(s.kind)))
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
	var entries []fileEntry
	if s.kind == Space {
		query := client.File.Query().Where(file.AccountIDEQ(account), filter).WithBlob()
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
		entries = make([]fileEntry, 0, len(files))
		for _, item := range files {
			entries = append(entries, activeEntry(item.ID, item.Path, item.Mode, item.ModifiedAt, item.Digest, item.Edges.Blob))
		}
	} else {
		query := s.specialFiles(client, account).Where(filter).WithBlob()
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
		entries = make([]fileEntry, 0, len(files))
		for _, item := range files {
			entries = append(entries, activeEntry(item.ID, item.Path, item.Mode, item.ModifiedAt, item.Digest, item.Edges.Blob))
		}
	}
	return entries, nil
}

func (s *ScopedStore) subtreeFiles(ctx context.Context, client *ent.Client, account, root string) ([]fileEntry, error) {
	const pageSize = 1000
	var entries []fileEntry
	var after string
	tree := pathTree(root)
	for {
		filter := func(selector *sql.Selector) {
			tree(selector)
			if after != "" {
				selector.Where(sql.GT(selector.C(file.FieldPath), []byte(after)))
			}
		}
		page, err := s.listFiles(ctx, client, account, filter, pageSize, ent.Asc(file.FieldPath))
		if err != nil {
			return nil, err
		}
		entries = append(entries, page...)
		if len(page) < pageSize {
			return entries, nil
		}
		after = page[len(page)-1].Path
	}
}

// Keep Ent's bulk statements below SQLite's parameter limits.
const fileBatchSize = 100

func (s *ScopedStore) createFiles(ctx context.Context, tx *ent.Tx, account string, entries []fileEntry) error {
	for batch := range slices.Chunk(entries, fileBatchSize) {
		if s.kind == Space {
			builders := make([]*ent.FileCreate, 0, len(batch))
			for _, entry := range batch {
				builders = append(builders, tx.File.Create().SetAccountID(account).SetPath([]byte(entry.Path)).
					SetMode(int64(entry.Mode)).SetModifiedAt(entry.Modified.UnixMilli()).SetNillableDigest(entry.digest))
			}
			if err := tx.File.CreateBulk(builders...).Exec(ctx); err != nil {
				return fileError(err)
			}
		} else {
			builders := make([]*ent.SpecialFileCreate, 0, len(batch))
			for _, entry := range batch {
				builders = append(builders, tx.SpecialFile.Create().SetAccountID(account).SetKind(string(s.kind)).
					SetPath([]byte(entry.Path)).SetMode(int64(entry.Mode)).SetModifiedAt(entry.Modified.UnixMilli()).
					SetNillableDigest(entry.digest))
			}
			if err := tx.SpecialFile.CreateBulk(builders...).Exec(ctx); err != nil {
				return fileError(err)
			}
		}
	}
	return nil
}

func (s *ScopedStore) overwriteFile(ctx context.Context, tx *ent.Tx, entry fileEntry) error {
	if s.kind == Space {
		return fileError(tx.File.UpdateOneID(entry.id).SetNillableDigest(entry.digest).
			SetMode(int64(entry.Mode)).SetModifiedAt(entry.Modified.UnixMilli()).Exec(ctx))
	}
	return fileError(tx.SpecialFile.UpdateOneID(entry.id).SetNillableDigest(entry.digest).
		SetMode(int64(entry.Mode)).SetModifiedAt(entry.Modified.UnixMilli()).Exec(ctx))
}

func (s *ScopedStore) renameFile(ctx context.Context, tx *ent.Tx, entry fileEntry) error {
	if s.kind == Space {
		return fileError(tx.File.UpdateOneID(entry.id).SetPath([]byte(entry.Path)).Exec(ctx))
	}
	return fileError(tx.SpecialFile.UpdateOneID(entry.id).SetPath([]byte(entry.Path)).Exec(ctx))
}

func (s *ScopedStore) deleteTree(ctx context.Context, tx *ent.Tx, account, name string) error {
	if s.kind == Space {
		_, err := tx.File.Delete().Where(file.AccountIDEQ(account), pathTree(name)).Exec(ctx)
		return err
	}
	_, err := tx.SpecialFile.Delete().Where(specialfile.AccountIDEQ(account), specialfile.KindEQ(string(s.kind)), pathTree(name)).Exec(ctx)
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
		if s.kind == Index {
			if _, err := tx.IndexDocument.Delete().Where(indexdocument.DigestIn(batch...),
				indexdocument.HasBlobWith(storedblob.Not(storedblob.HasSpecialFilesWith(specialfile.KindEQ(string(Index)))))).
				Exec(ctx); err != nil {
				return err
			}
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
		client.SpecialFile.Query().Where(specialfile.AccountIDEQ(account)).Modify(sumBlobSizes),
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
