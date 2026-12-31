package blob

import (
	"context"
	"io/fs"
	"path"
	"time"

	ent "clara/ent/cloud"
	storedblob "clara/ent/cloud/blob"
	"clara/ent/cloud/file"
	"entgo.io/ent/dialect"
)

// TransferSource binds enumeration, reads and cleanup to one snapshot. Object
// bytes stay in the blob store and are opened by immutable content revision.
type TransferSource struct {
	store       *ScopedStore
	owner, root string
	grant       *shareWriteCheck
	entries     map[string]transferVersion
	children    map[string][]string
}

type transferVersion struct {
	id, parent, modified, meta, size int64
	mode                             fs.FileMode
	publicID, revision               string
	checksum                         uint32
	hidden                           bool
}

func sourceVersion(e fileEntry) transferVersion {
	v := transferVersion{
		id: e.id, publicID: e.ID, parent: e.libraryParentID, modified: e.Modified.UnixMilli(), meta: e.MetaRevision,
		size: e.Size, mode: e.Mode, checksum: e.checksum, hidden: e.hidden,
	}
	if e.digest != nil {
		v.revision = *e.digest
	}
	return v
}

func (v transferVersion) entry(name string) Entry {
	return Entry{ID: v.publicID, Path: name, Size: v.size, Mode: v.mode, Modified: time.UnixMilli(v.modified), MetaRevision: v.meta}
}

func (s *ScopedStore) PrepareTransferSource(ctx context.Context, owner, root string) (*TransferSource, error) {
	name, err := s.mutableTree(root)
	if err != nil {
		return nil, err
	}
	source := &TransferSource{
		store: s, owner: owner, root: name,
		entries: make(map[string]transferVersion), children: make(map[string][]string),
	}
	if grant, ok := ctx.Value(shareWriteKey{}).(shareWriteCheck); ok {
		source.grant = &grant
	}
	err = source.scan(ctx, func(relative string, v transferVersion) error {
		if relative != "/" {
			parent := path.Dir(relative)
			dir, ok := source.entries[parent]
			if !ok || !dir.mode.IsDir() || s.kind == Space && dir.id != v.parent {
				return ErrVersionConflict
			}
			source.children[parent] = append(source.children[parent], relative)
		}
		source.entries[relative] = v
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, ok := source.entries["/"]; !ok {
		return nil, fs.ErrNotExist
	}
	return source, nil
}

func (s *Store) PrepareSharedTransferSource(ctx context.Context, actor, id, name string) (*TransferSource, error) {
	var source *TransferSource
	err := s.withSharedWrite(ctx, actor, id, name, false, func(ctx context.Context, scope *ScopedStore, owner, physical string, _ shareAccess) error {
		var err error
		source, err = scope.PrepareTransferSource(ctx, owner, physical)
		return err
	})
	return source, err
}

func (t *TransferSource) scan(ctx context.Context, visit func(string, transferVersion) error) error {
	s := t.store
	return s.db.Read(ctx, func(tx *ent.Tx) error {
		if t.grant != nil {
			if err := t.grant.verify(ctx, tx.Client(), t.owner); err != nil {
				return err
			}
		}
		if err := s.validateProjectFolders(ctx, tx, t.owner, t.root, false); err != nil {
			return err
		}
		q := s.nodes(tx.Client(), t.owner).Where(pathTree(t.root)).WithBlob(func(b *ent.BlobQuery) {
			b.Select(storedblob.FieldSize, storedblob.FieldChecksum)
		})
		q.Select(file.FieldID, file.FieldPublicID, file.FieldPath, file.FieldLibraryParentID, file.FieldLibraryHidden,
			file.FieldMode, file.FieldModifiedAt, file.FieldMetaRevision, file.FieldDigest)
		return visitFileRows(ctx, q, fileQueryPageSize, func(row *ent.File) error {
			e := nodeEntry(row)
			return visit(viewPath("/", t.root, e.Path), sourceVersion(e))
		})
	})
}

func (t *TransferSource) Root() Entry { return t.entries["/"].entry("/") }

func (t *TransferSource) Page(ctx context.Context, dir string, offset, limit int) ([]Entry, int, error) {
	if offset < 0 || limit < 1 || !t.entries[dir].mode.IsDir() {
		return nil, 0, fs.ErrInvalid
	}
	if err := t.authorize(ctx, dir); err != nil {
		return nil, 0, err
	}
	names := t.children[dir]
	total := len(names)
	if offset >= total {
		return nil, total, nil
	}
	names = names[offset : offset+min(limit, total-offset)]
	entries := make([]Entry, len(names))
	for i, name := range names {
		entries[i] = t.entries[name].entry(name)
	}
	return entries, total, nil
}

func (t *TransferSource) Download(ctx context.Context, name string) (DownloadContent, error) {
	v, ok := t.entries[name]
	if !ok || v.revision == "" {
		return DownloadContent{}, fs.ErrNotExist
	}
	if err := t.authorize(ctx, name); err != nil {
		return DownloadContent{}, err
	}
	return DownloadContent{Entry: v.entry(path.Join(t.root, name)), Revision: v.revision, checksum: v.checksum, Sensitive: t.grant != nil}, nil
}

// A share may have been revoked or a descendant moved out of the shared tree.
func (t *TransferSource) authorize(ctx context.Context, name string) error {
	if t.grant == nil {
		return ctx.Err()
	}
	return t.store.db.Read(ctx, func(tx *ent.Tx) error {
		if err := t.grant.verify(ctx, tx.Client(), t.owner); err != nil {
			return err
		}
		v := t.entries[name]
		exists, err := t.store.nodes(tx.Client(), t.owner).Where(file.IDEQ(v.id), filePath(path.Join(t.root, name))).Exist(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return ErrVersionConflict
		}
		return nil
	})
}

// Check rejects additions and changes before publishing the staged destination.
func (t *TransferSource) Check(ctx context.Context) error {
	count := 0
	err := t.scan(ctx, func(relative string, v transferVersion) error {
		if t.entries[relative] != v {
			return ErrVersionConflict
		}
		count++
		return nil
	})
	if err == nil && count != len(t.entries) {
		return ErrVersionConflict
	}
	return err
}

// Remove compares and removes exactly the entries read under the account lock.
// The write transaction also revalidates shared access and project protections.
func (t *TransferSource) Remove(ctx context.Context) error {
	s := t.store
	if t.grant != nil {
		ctx = context.WithValue(ctx, shareWriteKey{}, *t.grant)
	}
	return s.writeAccount(ctx, t.owner, s.kind != Space, func(tx *ent.Tx) error {
		q := s.nodes(tx.Client(), t.owner).Where(pathTree(t.root)).WithBlob()
		if s.db.Dialect() == dialect.Postgres {
			q.ForUpdate()
		}
		entries := make([]fileEntry, 0, len(t.entries))
		err := visitFileRows(ctx, q, fileQueryPageSize, func(row *ent.File) error {
			entry := nodeEntry(row)
			if t.entries[viewPath("/", t.root, entry.Path)] != sourceVersion(entry) {
				return ErrVersionConflict
			}
			entries = append(entries, entry)
			return nil
		})
		if err != nil {
			return err
		}
		if len(entries) != len(t.entries) {
			return ErrVersionConflict
		}
		return s.removeEntries(ctx, tx, t.owner, entries[0].Entry, entries)
	})
}
