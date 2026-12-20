package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
	"time"

	"clara/internal/db/ent"
)

// KnowledgeWriter creates immutable references in an owner's internal wiki
// namespace. It is available only while WriteKnowledge holds the owner lock.
type KnowledgeWriter struct {
	store   *ScopedStore
	ctx     context.Context
	tx      *ent.Tx
	account string
	uploads *[]string
}

// WriteKnowledge commits wiki metadata, logical quota and object references
// together, with the regular object upload rollback and GC coordination.
func (s *Store) WriteKnowledge(ctx context.Context, owner string, run func(*ent.Tx, *KnowledgeWriter) error) error {
	store := s.Scope(Knowledge)
	return s.writeUploads(ctx, owner, func(tx *ent.Tx, uploads *[]string) error {
		writer := &KnowledgeWriter{store: store, ctx: ctx, tx: tx, account: owner, uploads: uploads}
		return run(tx, writer)
	})
}

func (w *KnowledgeWriter) Write(name string, content []byte) error {
	source, err := sourceFromBytes(w.ctx, content)
	if err != nil {
		return err
	}
	return w.writeSource(name, source)
}

func (w *KnowledgeWriter) Replace(name string, content []byte) error {
	entry, err := w.store.findFile(w.ctx, w.tx.Client(), w.account, name)
	if err != nil {
		return err
	}
	_, err = w.store.replaceFileBytes(w.ctx, w.tx, w.account, entry, content, w.uploads)
	return err
}

// replaceFileBytes updates the existing node in place and releases the former blob reference.
func (s *ScopedStore) replaceFileBytes(ctx context.Context, tx *ent.Tx, owner string, entry fileEntry, content []byte, uploads *[]string) (string, error) {
	if entry.digest == nil {
		return "", fs.ErrInvalid
	}
	if err := s.checkSize(FileKind(content), int64(len(content))); err != nil {
		return "", err
	}
	now := time.Now().UnixMilli()
	if err := s.checkQuota(ctx, tx.Client(), owner, int64(len(content))-entry.Size, now); err != nil {
		return "", err
	}
	key, err := s.putBlob(ctx, tx, content, now, uploads)
	if err != nil || key == *entry.digest {
		return key, err
	}
	old := *entry.digest
	previousHeader := entry.header
	entry.digest, entry.header, entry.Modified = &key, documentHeader(content), time.UnixMilli(now)
	if err := s.overwriteFile(ctx, tx, entry, previousHeader, true); err != nil {
		return "", err
	}
	return key, s.releaseBlobs(ctx, tx, []string{old}, now)
}

func (w *KnowledgeWriter) WriteStaged(name string, staged *StagedContent) error {
	return w.writeSource(name, staged.source())
}

func (w *KnowledgeWriter) writeSource(name string, source contentSource) error {
	if err := w.store.checkSize(source.kind, source.Size); err != nil {
		return err
	}
	now := time.Now()
	if err := w.prepare(name, source.Size, now); err != nil {
		return err
	}
	digest, err := w.store.putBlobSource(w.ctx, w.tx, source, now.UnixMilli(), w.uploads)
	if err != nil {
		return err
	}
	var text string
	if strings.HasSuffix(name, "/page.md") || strings.HasSuffix(name, "/space.md") {
		text, err = contentHeader(source, nil)
		if err != nil {
			return err
		}
	}
	return w.publish(name, digest, source.Size, now, text)
}

// ClonePersonal shares an explicit ordinary-file reference as a snapshot.
// Its owner is the authenticated uploader, distinct from the wiki owner.
func (w *KnowledgeWriter) ClonePersonal(name, sourceAccount, sourceName string) (int64, error) {
	sourceName, err := Clean(sourceName)
	if err != nil || sourceName == "/" {
		return 0, fs.ErrInvalid
	}
	personal := &ScopedStore{storage: w.store.storage, kind: Space}
	source, err := personal.findFile(w.ctx, w.tx.Client(), sourceAccount, sourceName)
	if err != nil {
		return 0, err
	}
	if source.digest == nil {
		return 0, fs.ErrInvalid
	}
	now := time.Now()
	if err := w.prepare(name, source.Size, now); err != nil {
		return 0, err
	}
	return source.Size, w.publish(name, *source.digest, source.Size, now, source.header)
}

func (w *KnowledgeWriter) prepare(name string, size int64, now time.Time) error {
	clean, err := w.store.clean(name)
	if err != nil || clean != name || clean == "/" {
		return fs.ErrInvalid
	}
	if err := w.store.checkMissing(w.ctx, w.tx.Client(), w.account, name); err != nil {
		return err
	}
	if err := w.store.checkQuota(w.ctx, w.tx.Client(), w.account, size, now.UnixMilli()); err != nil {
		return err
	}
	return w.store.makeDirs(w.ctx, w.tx, w.account, path.Dir(name), 0755)
}

func (w *KnowledgeWriter) publish(name, digest string, size int64, now time.Time, text string) error {
	entry := fileEntry{Entry: Entry{Path: name, Mode: 0600, Size: size, Modified: now}, digest: &digest, header: text}
	return w.store.createFiles(w.ctx, w.tx, w.account, []fileEntry{entry})
}

func (w *KnowledgeWriter) Stat(name string) (Entry, error) {
	return w.store.stat(w.ctx, w.tx.Client(), w.account, name)
}

func (w *KnowledgeWriter) List(name string) ([]Entry, error) {
	entries, err := w.store.listFiles(w.ctx, w.tx.Client(), w.account, w.store.children(strings.TrimSuffix(name, "/")+"/"), 0)
	if err != nil {
		return nil, err
	}
	items := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.Entry)
	}
	return items, nil
}

func (w *KnowledgeWriter) Mkdir(name string) error {
	name, err := w.store.mutableTree(name)
	if err != nil {
		return err
	}
	return w.store.makeDirs(w.ctx, w.tx, w.account, name, 0755)
}

func (w *KnowledgeWriter) Move(from, to string) error {
	if err := w.store.checkMissing(w.ctx, w.tx.Client(), w.account, to); err != nil {
		return err
	}
	if err := w.store.makeDirs(w.ctx, w.tx, w.account, path.Dir(to), 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return w.store.renameTree(w.ctx, w.tx, w.account, from, to)
}

func (w *KnowledgeWriter) PatchMeta(name string, patch map[string]any, expected int64) (Entry, error) {
	return w.store.patchMeta(w.ctx, w.tx, w.account, name, patch, expected)
}

func (w *KnowledgeWriter) Remove(name string) error {
	clean, err := w.store.mutableTree(name)
	if err != nil || clean != name {
		return fs.ErrInvalid
	}
	entry, err := w.store.stat(w.ctx, w.tx.Client(), w.account, name)
	if err != nil {
		return err
	}
	return w.store.removeTree(w.ctx, w.tx, w.account, entry)
}

// KnowledgeContent resolves an immutable version using the same snapshot as
// the wiki authorization and page metadata query.
func (s *Store) KnowledgeContent(ctx context.Context, client *ent.Client, owner, name string) (DownloadContent, error) {
	store := s.Scope(Knowledge)
	clean, err := store.clean(name)
	if err != nil || clean != name || clean == "/" {
		return DownloadContent{}, fs.ErrInvalid
	}
	entry, err := store.findFile(ctx, client, owner, name)
	if err != nil {
		return DownloadContent{}, err
	}
	if entry.digest == nil {
		return DownloadContent{}, fs.ErrNotExist
	}
	return DownloadContent{Entry: entry.Entry, Revision: *entry.digest, checksum: entry.checksum}, nil
}

func (s *Store) KnowledgeStat(ctx context.Context, client *ent.Client, owner, name string) (Entry, error) {
	store := s.Scope(Knowledge)
	name, err := store.clean(name)
	if err != nil {
		return Entry{}, err
	}
	return store.stat(ctx, client, owner, name)
}

func (w *KnowledgeWriter) Read(name string) ([]byte, error) {
	entry, err := w.store.findFile(w.ctx, w.tx.Client(), w.account, name)
	if err != nil {
		return nil, err
	}
	if entry.digest == nil {
		return nil, fs.ErrNotExist
	}
	body, err := w.store.readVerifiedUncached(w.ctx, *entry.digest, entry.Size, entry.checksum)
	return fileContentResult(name, body, err)
}
