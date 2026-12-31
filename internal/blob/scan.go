package blob

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"io/fs"
	"time"

	ent "clara/ent/cloud"
	storedblob "clara/ent/cloud/blob"
	"clara/ent/cloud/file"

	"entgo.io/ent/dialect/sql"
)

// DirectoryPage projects only the file coordinates needed by the list tool.
// Joining sizes avoids loading all metadata and large IN clauses on wide folders.
func (s *Store) DirectoryPage(ctx context.Context, actor, conversation, share, name string, offset, limit int) ([]Entry, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fs.ErrInvalid
	}
	var entries []Entry
	var count int
	read := func(client *ent.Client, store *ScopedStore, account, dir, _ string) error {
		children, err := store.directoryChildren(ctx, client, account, dir)
		if err != nil {
			return err
		}
		query := store.nodes(client, account).Where(children)
		count, err = query.Clone().Count(ctx)
		if err != nil || offset >= count {
			return err
		}
		var rows []struct {
			Path       []byte
			Mode, Size int64
			ModifiedAt int64 `sql:"modified_at"`
		}
		err = query.Order(ent.Asc(file.FieldPath)).Offset(offset).Limit(min(limit, count-offset)).
			Select(file.FieldPath, file.FieldMode, file.FieldModifiedAt).
			Modify(func(sel *sql.Selector) {
				object := sql.Dialect(sel.Dialect()).Table(storedblob.Table)
				sel.LeftJoin(object).On(object.C(storedblob.FieldID), sel.C(file.FieldDigest)).
					AppendSelectExprAs(sql.ExprFunc(func(b *sql.Builder) {
						b.WriteString("COALESCE(").Ident(object.C(storedblob.FieldSize)).WriteString(",0)")
					}), "size")
			}).Scan(ctx, &rows)
		if err != nil {
			return err
		}
		for _, row := range rows {
			entries = append(entries, Entry{Path: string(row.Path), Mode: fs.FileMode(row.Mode), Size: row.Size, Modified: time.UnixMilli(row.ModifiedAt)})
		}
		return nil
	}
	if share != "" {
		err := s.withSharedRead(ctx, actor, share, name, read)
		return entries, count, err
	}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		return read(tx.Client(), s.ChatWorkspace(conversation), actor, name, "/")
	})
	return entries, count, err
}

// ScanFiles walks a physical subtree by stable file ID. A batch leaves the read
// transaction before any object IO, including on SQLite. Recheck shared grants
// at each boundary. Only file coordinates and storage revisions are needed.
func (s *Store) ScanFiles(ctx context.Context, actor, conversation string, root SearchRoot, visit func([]DownloadContent) bool) error {
	if root.Scope != Space {
		return fs.ErrInvalid
	}
	store := s.ScopedStore
	if actor == root.Account && conversation != "" {
		store = s.ChatWorkspace(conversation)
	}
	const batchSize = 256
	var after int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var rows []*ent.File
		err := s.db.Read(ctx, func(tx *ent.Tx) error {
			if actor != root.Account {
				permitted, err := s.permittedSearchRoots(ctx, tx.Client(), actor, []SearchRoot{root})
				if err != nil {
					return err
				}
				if len(permitted) == 0 {
					return fs.ErrPermission
				}
			}
			query := store.nodes(tx.Client(), root.Account).Where(file.DigestNotNil())
			if root.Path != "/" {
				query.Where(pathTree(root.Path))
			}
			query.Where(file.IDGT(after))
			var err error
			rows, err = query.Order(ent.Asc(file.FieldID)).Limit(batchSize).WithBlob(func(q *ent.BlobQuery) {
				q.Select(storedblob.FieldSize, storedblob.FieldChecksum)
			}).Select(file.FieldID, file.FieldPath, file.FieldMode, file.FieldDigest, file.FieldModifiedAt).All(ctx)
			return err
		})
		if err != nil {
			return err
		}
		contents := make([]DownloadContent, 0, len(rows))
		for _, row := range rows {
			item := activeEntry(row.ID, row.Path, row.Mode, row.ModifiedAt, row.Digest, row.Edges.Blob)
			if !item.Mode.IsRegular() {
				continue
			}
			item.Path = viewPath(root.Virtual, root.Path, item.Path)
			contents = append(contents, DownloadContent{Entry: item.Entry, Revision: *item.digest, checksum: item.checksum, Sensitive: actor != root.Account})
		}
		if len(contents) > 0 && !visit(contents) || len(rows) < batchSize {
			return ctx.Err()
		}
		after = rows[len(rows)-1].ID
	}
}

// OpenScanFile reuses verified small objects and streams larger files. A
// content-specific size override needs only the prefix, except for Office ZIPs.
func (s *Store) OpenScanFile(ctx context.Context, content DownloadContent) (io.ReadCloser, error) {
	if content.empty {
		return s.OpenDownload(ctx, content)
	}
	if cacheableBlobSize(content.Size) {
		s.mu.RLock()
		body, err := s.readFileBlob(ctx, content.Path, content.Revision, content.Size, content.checksum)
		s.mu.RUnlock()
		if err != nil {
			return nil, err
		}
		if err := s.CheckFile(body); err != nil {
			return nil, err
		}
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	reader, err := s.OpenDownload(ctx, content)
	if err != nil {
		return nil, err
	}
	if !s.HasFileOverrides() {
		if err := s.checkSize("", content.Size); err != nil {
			_ = reader.Close()
			return nil, err
		}
		return reader, nil
	}
	buffer := bufio.NewReader(reader)
	prefix, err := buffer.Peek(512)
	//nolint:errorlint // Only a clean EOF allows Peek to return a short file prefix.
	if err != nil && err != io.EOF {
		_ = reader.Close()
		return nil, err
	}
	kind := prefixKind(prefix)
	if kind == "zip" {
		kind = officeKind(scanReaderAt{ctx, s, content}, content.Size)
	}
	if err := s.checkSize(kind, content.Size); err != nil {
		_ = reader.Close()
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{buffer, reader}, nil
}

type scanReaderAt struct {
	ctx     context.Context
	store   *Store
	content DownloadContent
}

func (r scanReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if offset >= r.content.Size {
		return 0, io.EOF
	}
	reader, err := r.store.OpenDownloadRange(r.ctx, r.content, offset, min(int64(len(p)), r.content.Size-offset))
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	return io.ReadFull(reader, p)
}

// ReadScanRange applies the same type limits as OpenScanFile before fetching a
// slice of an immutable revision. Complete reads still verify the object.
func (s *Store) ReadScanRange(ctx context.Context, content DownloadContent, offset, limit int64) ([]byte, error) {
	if offset < 0 || limit < 0 {
		return nil, fs.ErrInvalid
	}
	if cacheableBlobSize(content.Size) || offset == 0 && limit >= content.Size {
		r, err := s.OpenScanFile(ctx, content)
		if err != nil {
			return nil, err
		}
		body, err := readBlobBody(r, nil)
		if err != nil || offset >= int64(len(body)) {
			return nil, err
		}
		return body[offset : offset+min(limit, int64(len(body))-offset)], nil
	}
	if s.HasFileOverrides() {
		r, err := s.OpenScanFile(ctx, content)
		if err != nil {
			return nil, err
		}
		if err := r.Close(); err != nil {
			return nil, err
		}
	} else if err := s.checkSize("", content.Size); err != nil {
		return nil, err
	}
	if offset >= content.Size || limit == 0 {
		return nil, nil
	}
	n := min(limit, content.Size-offset)
	body, err := readBlobBody(s.OpenDownloadRange(ctx, content, offset, n))
	if err == nil && int64(len(body)) != n {
		return nil, io.ErrUnexpectedEOF
	}
	return body, err
}
