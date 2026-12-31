package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	ent "clara/ent/cloud"
)

// ScopedWriter is bound to one account and namespace for the duration of WriteScoped.
type ScopedWriter struct {
	store   *ScopedStore
	ctx     context.Context
	tx      *ent.Tx
	account string
	uploads *[]string
}

type KnowledgeWriter = ScopedWriter

type ScopedWrite struct {
	root     *Store
	actor    string
	accounts []string
	ctx      context.Context
	tx       *ent.Tx
	uploads  *[]string
}

// WriteScoped locks all owners in a stable order. Authorize operations and
// persist business records inside run, using the supplied transaction.
func (s *Store) WriteScoped(ctx context.Context, actor string, owners []string, run func(*ent.Tx, *ScopedWrite) error) error {
	accounts := slices.Clone(owners)
	slices.Sort(accounts)
	accounts = slices.Compact(accounts)
	if len(accounts) == 0 || accounts[0] == "" || actor == "" {
		return fs.ErrInvalid
	}
	var uploads []string
	err := s.writeAccounts(ctx, accounts, true, func(tx *ent.Tx) error {
		return s.publishUpload(ctx, tx, actor, func() error {
			return run(tx, &ScopedWrite{root: s, actor: actor, accounts: accounts, ctx: ctx, tx: tx, uploads: &uploads})
		})
	})
	return s.cleanupFailedUploads(ctx, err, uploads)
}

func (batch *ScopedWrite) For(owner string, scope Scope) (*ScopedWriter, error) {
	if _, ok := slices.BinarySearch(batch.accounts, owner); !ok {
		return nil, fs.ErrPermission
	}
	return &ScopedWriter{store: batch.root.ScopeFor(scope, batch.actor), ctx: batch.ctx, tx: batch.tx, account: owner, uploads: batch.uploads}, nil
}

func (s *Store) WriteKnowledge(ctx context.Context, actor, owner string, run func(*ent.Tx, *KnowledgeWriter) error) error {
	return s.WriteScoped(ctx, actor, []string{owner}, func(tx *ent.Tx, batch *ScopedWrite) error {
		w, err := batch.For(owner, Space)
		if err != nil {
			return err
		}
		return run(tx, w)
	})
}

func (w *ScopedWriter) WriteStaged(name string, content *StagedContent) error {
	return w.writeSource(name, content.source())
}

func (w *ScopedWriter) validate(name string) error {
	clean, err := w.store.clean(name)
	if err != nil {
		return err
	}
	if clean != name {
		return fs.ErrInvalid
	}
	return nil
}

// CloneFrom publishes an independent reference without re-uploading the object.
func (w *ScopedWriter) CloneFrom(src *ScopedWriter, from, to string) error {
	if src.tx != w.tx {
		return fs.ErrInvalid
	}
	if err := src.validate(from); err != nil {
		return err
	}
	entry, err := src.store.findFile(w.ctx, w.tx.Client(), src.account, from)
	if err != nil {
		return err
	}
	if entry.digest == nil {
		return fs.ErrInvalid
	}
	if err := w.store.checkCopyLimits(w.ctx, []fileEntry{entry}); err != nil {
		return err
	}
	now := time.Now()
	if err := w.prepare(to, entry.Size, now); err != nil {
		return err
	}
	return w.publish(to, *entry.digest, entry.Size, now, entry.header)
}

func (w *ScopedWriter) Write(name string, content []byte) error {
	source, err := sourceFromBytes(w.ctx, content)
	if err != nil {
		return err
	}
	return w.writeSource(name, source)
}

func (w *ScopedWriter) Replace(name string, content []byte) error {
	if err := w.validate(name); err != nil {
		return err
	}
	entry, err := w.store.findFile(w.ctx, w.tx.Client(), w.account, name)
	if err != nil {
		return err
	}
	_, err = w.store.replaceFileBytes(w.ctx, w.tx, w.account, entry, content, w.uploads)
	return err
}

// replaceFileBytes updates the existing node in place and releases the former blob reference.
func (s *ScopedStore) replaceFileBytes(ctx context.Context, tx *ent.Tx, owner string, entry fileEntry, content []byte, uploads *[]string) (string, error) {
	source, err := sourceFromBytes(ctx, content)
	if err != nil {
		return "", err
	}
	return s.replaceFileSource(ctx, tx, owner, entry, source, uploads)
}

func (s *ScopedStore) replaceFileSource(ctx context.Context, tx *ent.Tx, owner string, entry fileEntry, source contentSource, uploads *[]string) (string, error) {
	if entry.digest == nil {
		return "", fs.ErrInvalid
	}
	if s.kind == Space {
		var staged *StagedContent
		var err error
		source, staged, err = s.normalizeSource(ctx, entry.Path, source)
		if err != nil {
			return "", err
		}
		if staged != nil {
			defer staged.Close()
		}
	}
	header, err := contentHeader(source, nil)
	if err != nil {
		return "", err
	}
	if err := s.checkSize(source.kind, source.Size); err != nil {
		return "", err
	}
	now := time.Now().UnixMilli()
	if err := s.checkQuota(ctx, tx.Client(), owner, source.Size-entry.Size, now); err != nil {
		return "", err
	}
	key, err := s.putBlobSource(ctx, tx, source, now, uploads)
	if err != nil || key == *entry.digest {
		return key, err
	}
	old := *entry.digest
	previousHeader := entry.header
	entry.digest, entry.header, entry.Modified = &key, header, time.UnixMilli(now)
	if err := s.overwriteFile(ctx, tx, entry, previousHeader, true); err != nil {
		return "", err
	}
	return key, s.releaseBlobs(ctx, tx, []string{old}, now)
}

func (w *ScopedWriter) writeSource(name string, source contentSource) error {
	if w.store.kind == Space || w.store.kind.isChatOutput() {
		var staged *StagedContent
		var err error
		source, staged, err = w.store.normalizeSource(w.ctx, name, source)
		if err != nil {
			return err
		}
		if staged != nil {
			defer staged.Close()
		}
	}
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
	if strings.EqualFold(path.Ext(name), ".md") {
		text, err = contentHeader(source, nil)
		if err != nil {
			return err
		}
	}
	return w.publish(name, digest, source.Size, now, text)
}

func (w *ScopedWriter) prepare(name string, size int64, now time.Time) error {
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

func (w *ScopedWriter) publish(name, digest string, size int64, now time.Time, text string) error {
	entry := fileEntry{Entry: Entry{Path: name, Mode: 0600, Size: size, Modified: now}, digest: &digest, header: text}
	return w.store.createFiles(w.ctx, w.tx, w.account, []fileEntry{entry})
}

func (w *ScopedWriter) Stat(name string) (Entry, error) {
	if err := w.validate(name); err != nil {
		return Entry{}, err
	}
	return w.store.stat(w.ctx, w.tx.Client(), w.account, name)
}

func (w *ScopedWriter) Mkdir(name string) error {
	name, err := w.store.mutableTree(name)
	if err != nil {
		return err
	}
	return w.store.makeDirs(w.ctx, w.tx, w.account, name, 0755)
}

func (w *ScopedWriter) Move(from, to string) error {
	for _, name := range []string{from, to} {
		clean, err := w.store.mutableTree(name)
		if err != nil || clean != name {
			return fs.ErrInvalid
		}
	}
	if err := w.store.checkMissing(w.ctx, w.tx.Client(), w.account, to); err != nil {
		return err
	}
	if err := w.store.makeDirs(w.ctx, w.tx, w.account, path.Dir(to), 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return w.store.renameTree(w.ctx, w.tx, w.account, from, to, w.uploads)
}

func (w *ScopedWriter) PatchMeta(name string, patch map[string]any, expected int64) (Entry, error) {
	if err := w.validate(name); err != nil {
		return Entry{}, err
	}
	return w.store.patchMeta(w.ctx, w.tx, w.account, name, patch, expected)
}

func (w *ScopedWriter) Remove(name string) error {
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
// the file authorization and metadata query.
func (s *Store) KnowledgeContent(ctx context.Context, client *ent.Client, owner, name string) (DownloadContent, error) {
	store := s.Scope(Space)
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
	return entry.downloadContent(), nil
}

func (w *ScopedWriter) Read(name string) ([]byte, error) {
	if err := w.validate(name); err != nil {
		return nil, err
	}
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
