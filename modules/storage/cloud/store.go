package blob

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/archiveobject"
	storedblob "clara/ent/cloud/blob"
	"clara/ent/cloud/file"
	"clara/internal/config"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/sharing/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/tool/fs/workspace"
	"clara/pkg/util/cache"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
)

type Scope string

const (
	Space                Scope = ""
	Instructions         Scope = "instructions"
	ResidentInstructions Scope = "resident_instructions"
	Memory               Scope = "memory"
	HomeGreetings        Scope = "home_greetings"

	InstructionsPath = "/AGENTS.md"
	MemoryPath       = "/MEMORY.md"
	defaultRetention = 7 * 24 * time.Hour
)

var ErrQuota = errors.New("account storage quota exceeded")

type Store struct {
	*sharing.Service
	*ScopedStore
}

type ScopedStore struct {
	*storage
	kind                  Scope
	conversation          string
	creatorID             string
	batchChanges, changed bool
}

type storage struct {
	db            *store.Store
	backend       backend
	contents      *cache.Cache[string, cachedBlob]
	thumbnails    *cache.Cache[thumbnailKey, Thumbnail]
	mu            sync.RWMutex
	archives      archiveRuntime
	initialLimits runtimesettings.Storage
	settings      *runtimesettings.Store
	config        config.Env
}

type Entry struct {
	ID           string
	Path         string
	Mode         fs.FileMode
	Size         int64
	Modified     time.Time
	Meta         map[string]any
	MetaRevision int64
}

func New(_ context.Context, database *store.Store, cfg config.Env) (*Store, error) {
	backend, err := openBackend(cfg)
	if err != nil {
		return nil, err
	}
	retention := cfg.TrashRetention
	if retention == 0 {
		retention = defaultRetention
	}
	data := &storage{
		db: database, backend: backend, config: cfg,
		contents:      newContentCache(),
		thumbnails:    newThumbnailCache(),
		initialLimits: runtimesettings.Storage{MaxFileBytes: cfg.MaxFileBytes, TrashRetention: retention},
	}
	root := &Store{ScopedStore: &ScopedStore{storage: data, kind: Space}}
	root.Service = sharing.New(database, sharing.Resources{ValidID: ValidFileID, Active: activeStorageAccount, Write: root.writeAccount, Changed: root.recordShareActivity})
	return root, nil
}

func (s *Store) Close() {
	s.contents.Close()
	s.thumbnails.Close()
}

type scopePolicy func(string) error

// ScopeFor keeps quota on the account passed to storage operations and records the actual creator.
func (s *Store) ScopeFor(kind Scope, actor string) *ScopedStore {
	scope := s.Scope(kind)
	scope.creatorID = actor
	return scope
}

func (s *Store) Scope(kind Scope) *ScopedStore {
	return &ScopedStore{storage: s.storage, kind: kind}
}

// UseRuntimeSettings attaches the active limits before the store is shared.
func (s *Store) UseRuntimeSettings(settings *runtimesettings.Store) {
	s.settings = settings
	if remote, ok := s.backend.(objectStore); ok {
		remote.settings = settings
		s.backend = remote
	}
}

func (s *storage) limits() runtimesettings.Storage {
	if s.settings != nil {
		return s.settings.Storage()
	}
	return s.initialLimits
}

func (s *storage) MaxFileBytes() int64 { return s.limits().MaxFileBytes }

func (s *storage) values() runtimesettings.Values {
	if s.settings != nil {
		return s.settings.Current()
	}
	v := runtimesettings.Defaults()
	if s.initialLimits.MaxFileBytes > 0 {
		v.Storage = s.initialLimits
	}
	return v
}

func (s *Store) Limits() runtimesettings.Limits {
	if s == nil || s.ScopedStore == nil {
		return runtimesettings.DefaultLimits()
	}
	return s.values().Limits()
}

func (s *Store) HasFileOverrides() bool {
	v := s.values()
	l := v.Limits()
	n := v.Storage.MaxFileBytes
	return l.PDFBytes != n || l.ImageBytes != n || l.OfficeBytes != n || l.TextBytes != n || l.VideoBytes != n || l.AudioBytes != n
}

func (s *Store) FileLimit(kind string) int64 {
	if s == nil || s.ScopedStore == nil {
		return runtimesettings.Defaults().Storage.MaxFileBytes
	}
	return s.fileLimit(kind)
}

func (s *storage) fileLimit(kind string) int64 {
	v := s.values()
	if n := v.Limits().FileLimit(kind); n > 0 {
		return n
	}
	return v.Storage.MaxFileBytes
}

// Upload preparation has no content to inspect yet. Check the actual type before publishing.
func (s *storage) MaxUploadBytes() int64 {
	v := s.values()
	l := v.Limits()
	return max(v.Storage.MaxFileBytes, l.PDFBytes, l.ImageBytes, l.OfficeBytes, l.TextBytes, l.AudioBytes, l.VideoBytes)
}

const MaxPathBytes = 4096

func Clean(name string) (string, error) {
	return workspace.Resolver{MaxPathBytes: MaxPathBytes}.Clean(name)
}

func (s *ScopedStore) clean(name string) (string, error) {
	name, err := Clean(name)
	if err != nil {
		return "", err
	}
	if s.kind == Space || s.kind.isChatOutput() {
		return name, nil
	}
	if !utf8.ValidString(name) {
		return "", fs.ErrInvalid
	}
	if policy := scopePolicies[string(s.kind)]; policy != nil {
		return name, policy(name)
	}
	switch s.kind {
	case Instructions, ResidentInstructions:
		if name == "/" || name == InstructionsPath {
			return name, nil
		}
	case Memory:
		if name == "/" || name == MemoryPath {
			return name, nil
		}
	case HomeGreetings:
		if name == "/" || name == HomeGreetingsPath {
			return name, nil
		}
	}
	return "", fs.ErrPermission
}

func (s *ScopedStore) mutableTree(name string) (string, error) {
	name, err := s.clean(name)
	if err != nil {
		return "", err
	}
	if name == "/" || s.kind.virtualTextFile() {
		return "", fs.ErrPermission
	}
	return name, nil
}

func (s *ScopedStore) Stat(ctx context.Context, account, name string) (Entry, error) {
	name, err := s.clean(name)
	if err != nil {
		return Entry{}, err
	}
	var entry Entry
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		entry, err = s.stat(ctx, tx.Client(), account, name)
		return err
	})
	return entry, err
}

func isFileLookupMiss(err error) bool {
	//nolint:errorlint // A joined error can include a failed transaction rollback.
	return err == fs.ErrNotExist
}

func (s *ScopedStore) stat(ctx context.Context, client *ent.Client, account, name string) (Entry, error) {
	if name == "/" {
		return Entry{Path: "/", Mode: fs.ModeDir | 0755}, nil
	}
	entry, err := s.findFile(ctx, client, account, name)
	if isFileLookupMiss(err) && s.kind.virtualTextFile() {
		return Entry{Path: name, Mode: 0600, Modified: time.UnixMilli(0)}, nil
	}
	return s.entryView(entry), err
}

func (s *ScopedStore) List(ctx context.Context, account, name string) ([]Entry, error) {
	name, err := s.clean(name)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		children, err := s.directoryChildren(ctx, client, account, name)
		if err != nil {
			return err
		}
		switch s.kind {
		case Instructions, ResidentInstructions, Memory:
			single := InstructionsPath
			if s.kind == Memory {
				single = MemoryPath
			}
			entry, err := s.stat(ctx, client, account, single)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			entries = []Entry{entry}
			return nil
		}
		return visitFilesByPath(ctx, s.nodes(client, account).Where(children), func(entry fileEntry) {
			entries = append(entries, s.entryView(entry))
		})
	})
	return entries, err
}

func (s *ScopedStore) Read(ctx context.Context, account, name string) ([]byte, error) {
	body, _, err := s.ReadVersion(ctx, account, name)
	return body, err
}

func (s *ScopedStore) ReadVersion(ctx context.Context, account, name string) ([]byte, string, error) {
	return s.ReadChanged(ctx, account, name, "")
}

var emptyDigest = fmt.Sprintf("%x", sha256.Sum256(nil))

func (s *ScopedStore) Revision(ctx context.Context, account, name string) (string, error) {
	name, err := s.clean(name)
	if err != nil {
		return "", err
	}
	var digest string
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		entry, err := s.findFile(ctx, tx.Client(), account, name)
		switch {
		case err == nil && entry.digest != nil:
			digest = *entry.digest
			return nil
		case err != nil && !isFileLookupMiss(err):
			return err
		case s.kind.virtualTextFile() && name != "/":
			digest = emptyDigest
			return nil
		default:
			return fs.ErrNotExist
		}
	})
	return digest, err
}

// ReadChanged returns a nil body when the supplied content digest is current.
func (s *ScopedStore) ReadChanged(ctx context.Context, account, name, previousDigest string) ([]byte, string, error) {
	name, err := s.clean(name)
	if err != nil {
		return nil, "", err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var entry fileEntry
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		entry, err = s.findFile(ctx, tx.Client(), account, name)
		return err
	})
	if isFileLookupMiss(err) || err == nil && entry.digest == nil {
		if s.kind.virtualTextFile() && name != "/" {
			if previousDigest == emptyDigest {
				return nil, emptyDigest, nil
			}
			return []byte{}, emptyDigest, nil
		}
		return nil, "", fs.ErrNotExist
	}
	if err != nil {
		return nil, "", err
	}
	key := *entry.digest
	if previousDigest == key {
		return nil, key, nil
	}
	body, err := s.readFileBlob(ctx, name, key, entry.Size, entry.checksum)
	return body, key, err
}

func (s *storage) putBlob(ctx context.Context, tx *ent.Tx, body []byte, now int64, uploads *[]string) (string, error) {
	source, err := sourceFromBytes(ctx, body)
	if err != nil {
		return "", err
	}
	return s.putBlobSource(ctx, tx, source, now, uploads)
}

func (s *storage) writeUploads(ctx context.Context, account string, run func(*ent.Tx, *[]string) error) error {
	var uploads []string
	err := s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		uploader := account
		if check, ok := ctx.Value(shareWriteKey{}).(shareWriteCheck); ok {
			uploader = check.actor
		}
		return s.publishUpload(ctx, tx, uploader, func() error { return run(tx, &uploads) })
	})
	return s.cleanupFailedUploads(ctx, err, uploads)
}

func (s *storage) cleanupFailedUploads(ctx context.Context, err error, uploads []string) error {
	if err == nil || len(uploads) == 0 {
		return err
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.settings.Limits().HTTPTimeout)
	defer cancel()
	return errors.Join(err, s.discardUploads(cleanup, uploads))
}

// An object upload can outlive a rolled-back database write. Recheck the
// metadata under the same lock used by uploads before deleting any object.
func (s *storage) discardUploads(ctx context.Context, uploads []string) error {
	return s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		var failures error
		for batch := range slices.Chunk(uploads, fileBatchSize) {
			keys, err := tx.Blob.Query().Where(storedblob.IDIn(batch...)).IDs(ctx)
			if err != nil {
				return errors.Join(failures, err)
			}
			pending, err := tx.ArchiveObject.Query().Where(archiveobject.DigestIn(batch...)).Select(archiveobject.FieldDigest).Strings(ctx)
			if err != nil {
				return err
			}
			keys = append(keys, pending...)
			slices.Sort(keys)
			for _, key := range batch {
				if _, exists := slices.BinarySearch(keys, key); !exists {
					failures = errors.Join(failures, s.removeBlob(ctx, key))
				}
			}
		}
		return failures
	})
}

// Account locks serialize directory mutations and quota checks on PostgreSQL.
func (s *storage) writeAccount(ctx context.Context, account string, objects bool, run func(*ent.Tx) error) error {
	return s.writeAccounts(ctx, []string{account}, objects, run)
}

func (s *storage) writeAccounts(ctx context.Context, accounts []string, objects bool, run func(*ent.Tx) error) error {
	return s.db.Write(ctx, func(tx *ent.Tx) error {
		if objects {
			if err := s.db.LockInstallation(ctx, tx); err != nil {
				return err
			}
		}
		for _, account := range accounts {
			if _, err := s.db.LockAccount(ctx, tx, account); err != nil {
				return fileError(err)
			}
			if check, ok := ctx.Value(shareWriteKey{}).(shareWriteCheck); ok {
				if err := check.verify(ctx, tx.Client(), account); err != nil {
					return err
				}
			}
			if err := checkProjectInstructions(ctx, tx.Client(), account); err != nil {
				return err
			}
		}
		return run(tx)
	})
}

func (s *ScopedStore) Write(ctx context.Context, account, name string, body []byte, mode fs.FileMode, parents, overwrite bool) error {
	return s.write(ctx, account, name, body, mode, parents, overwrite, "")
}

func (s *ScopedStore) WriteIfMatch(ctx context.Context, account, name string, body []byte, mode fs.FileMode, parents bool, revision string) error {
	if revision == "" {
		return fs.ErrInvalid
	}
	return s.write(ctx, account, name, body, mode, parents, true, revision)
}

func (s *ScopedStore) write(ctx context.Context, account, name string, body []byte, mode fs.FileMode, parents, overwrite bool, revision string) error {
	source, err := sourceFromBytes(ctx, body)
	if err != nil {
		return err
	}
	_, err = s.writeSource(ctx, account, name, source, mode, parents, overwrite, revision)
	return err
}

func (s *ScopedStore) WriteStream(ctx context.Context, account, name string, reader io.Reader, mode fs.FileMode, parents, overwrite bool, revision string) (string, error) {
	if staged, ok := reader.(*uploadBody); ok && !strings.EqualFold(path.Ext(name), ".md") && s.kind == Space && s.values().Overrides.OfficeBytes == 0 {
		stream := bufio.NewReader(staged)
		signature, _ := stream.Peek(512)
		if prefixKind(signature) == "image" {
			content, err := stageContent(ctx, stream, staged.size, s.storage)
			if err != nil {
				return "", err
			}
			defer content.Close()
			if content.Size != staged.size {
				return "", io.ErrUnexpectedEOF
			}
			return s.WriteStaged(ctx, account, name, content, mode, parents, overwrite, revision)
		}
		var prefix headerPrefix
		meta, err := scanContent(ctx, stream, staged.size, &prefix)
		if err != nil {
			return "", err
		}
		if meta.Size != staged.size {
			return "", io.ErrUnexpectedEOF
		}
		return s.writeSource(ctx, account, name, contentSource{contentMeta: meta, stage: staged, header: documentHeader(prefix.Bytes())}, mode, parents, overwrite, revision)
	}
	limit := s.MaxUploadBytes()
	staged, err := stageContent(ctx, reader, limit, s.storage)
	if err != nil {
		return "", err
	}
	defer staged.Close()
	return s.WriteStaged(ctx, account, name, staged, mode, parents, overwrite, revision)
}

func (s *ScopedStore) WriteStaged(ctx context.Context, account, name string, staged *StagedContent, mode fs.FileMode, parents, overwrite bool, revision string) (string, error) {
	return s.writeSource(ctx, account, name, staged.source(), mode, parents, overwrite, revision)
}

func (s *ScopedStore) writeSource(ctx context.Context, account, name string, source contentSource, mode fs.FileMode, parents, overwrite bool, revision string) (string, error) {
	name, err := s.clean(name)
	if err != nil {
		return "", err
	}
	if name == "/" {
		return "", fs.ErrPermission
	}
	if s.kind == Space || s.kind.isChatOutput() {
		var staged *StagedContent
		source, staged, err = s.normalizeSource(ctx, name, source)
		if err != nil {
			return "", err
		}
		if staged != nil {
			defer staged.Close()
		}
	}
	if err := s.checkSize(source.kind, source.Size); err != nil {
		return "", err
	}
	if s.kind.virtualTextFile() {
		if !overwrite {
			return "", fs.ErrExist
		}
		mode = 0600
	}
	if s.kind.virtualTextFile() || s.kind == HomeGreetings || ctx.Value(projectInstructionsKey{}) != nil {
		if err := validateText(ctx, source); err != nil {
			return "", err
		}
	}
	header, err := contentHeader(source, nil)
	if err != nil {
		return "", err
	}
	s.prepareImage(ctx, &source)
	var written string
	err = s.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error {
		client := tx.Client()
		if parents {
			if err := s.makeDirs(ctx, tx, account, path.Dir(name), 0755); err != nil {
				return err
			}
		} else if err := s.isDirectory(ctx, client, account, path.Dir(name)); err != nil {
			return err
		}
		previous, err := s.findFile(ctx, client, account, name)
		if err != nil && !isFileLookupMiss(err) {
			return err
		}
		existing := err == nil
		var digest string
		switch {
		case previous.digest != nil:
			digest = *previous.digest
		case !existing && (s.kind.virtualTextFile() || s.kind == Space):
			digest = emptyDigest
		}
		if revision != "" && revision != digest {
			return ErrVersionConflict
		}
		if existing && (!overwrite || previous.Mode.IsDir()) {
			return fs.ErrExist
		}
		now := time.Now().UnixMilli()
		if err := s.checkQuota(ctx, client, account, source.Size-previous.Size, now); err != nil {
			return err
		}
		key, err := s.putBlobSource(ctx, tx, source, now, uploads)
		if err != nil {
			return err
		}
		written = key
		setUploadRevision(ctx, key)
		mode = mode.Perm()
		if existing && (s.kind.virtualTextFile() || s.kind == Space && revision != "") {
			mode = previous.Mode
		}
		entry := fileEntry{Entry: Entry{Path: name, Mode: mode, Modified: time.UnixMilli(now)}, digest: &key, id: previous.id, header: header}
		if !existing {
			return s.createFiles(ctx, tx, account, []fileEntry{entry})
		}
		changed := digest != source.SHA512 || previous.Mode != mode
		if err := s.overwriteFile(ctx, tx, entry, previous.header, changed); err != nil {
			return err
		}
		if previous.digest != nil && digest != key {
			return s.releaseBlobs(ctx, tx, []string{digest}, now)
		}
		return nil
	})
	return written, err
}

func (s *ScopedStore) isDirectory(ctx context.Context, client *ent.Client, account, name string) error {
	entry, err := s.stat(ctx, client, account, name)
	if err != nil {
		return err
	}
	if !entry.Mode.IsDir() {
		return fs.ErrInvalid
	}
	return nil
}

func (s *ScopedStore) makeDirs(ctx context.Context, tx *ent.Tx, account, name string, mode fs.FileMode) error {
	if name == "/" {
		return nil
	}
	if err := s.makeDirs(ctx, tx, account, path.Dir(name), mode); err != nil {
		return err
	}
	err := s.isDirectory(ctx, tx.Client(), account, name)
	if errors.Is(err, fs.ErrNotExist) {
		return s.createDirectory(ctx, tx, account, name, mode)
	}
	return err
}

func (s *ScopedStore) createDirectory(ctx context.Context, tx *ent.Tx, account, name string, mode fs.FileMode) error {
	return s.createFiles(ctx, tx, account, []fileEntry{{Entry: Entry{
		Path: name, Mode: fs.ModeDir | mode.Perm(), Modified: time.Now(),
	}}})
}

func (s *ScopedStore) Mkdir(ctx context.Context, account, name string, mode fs.FileMode, parents bool) error {
	if s.kind == HomeGreetings {
		return fs.ErrPermission
	}
	name, err := s.clean(name)
	if err != nil {
		return err
	}
	if s.kind.virtualTextFile() || name == "/" && s.kind != Space {
		return fs.ErrPermission
	}
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		if parents {
			return s.makeDirs(ctx, tx, account, name, mode)
		}
		if name == "/" {
			return fs.ErrExist
		}
		if err := s.isDirectory(ctx, tx.Client(), account, path.Dir(name)); err != nil {
			return err
		}
		return s.createDirectory(ctx, tx, account, name, mode)
	})
}

func (s *ScopedStore) Rename(ctx context.Context, account, oldName, newName string) error {
	oldName, err := s.mutableTree(oldName)
	if err != nil {
		return err
	}
	newName, err = s.mutableTree(newName)
	if err != nil {
		return err
	}
	if strings.HasPrefix(newName, oldName+"/") {
		return fs.ErrInvalid
	}
	if oldName == newName {
		_, err := s.Stat(ctx, account, oldName)
		return err
	}
	return s.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error {
		client := tx.Client()
		if err := s.isDirectory(ctx, client, account, path.Dir(newName)); err != nil {
			return err
		}
		if err := s.checkMissing(ctx, client, account, newName); err != nil {
			return err
		}
		return s.renameTree(ctx, tx, account, oldName, newName, uploads)
	})
}

// RenameReplacing moves a tree and applies the scope's removal policy to an
// existing target in the same transaction.
func (s *ScopedStore) RenameReplacing(ctx context.Context, account, from, to string) error {
	if from == to {
		return s.Rename(ctx, account, from, to)
	}
	return s.transferTree(ctx, account, from, to, TreeTransfer{Move: true, Overwrite: true}, false, nil)
}

func (s *ScopedStore) renameTree(ctx context.Context, tx *ent.Tx, account, from, to string, uploads *[]string) error {
	if err := s.checkProjectFolders(ctx, tx, account, from); err != nil {
		return err
	}
	entries, err := s.moveEntries(ctx, tx.Client(), account, from, to)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := s.renameFile(ctx, tx, entry); err != nil {
			return err
		}
	}
	if err := s.recordSharedTreeActivity(ctx, tx, entries); err != nil {
		return err
	}
	return s.syncMovedTitles(ctx, tx, account, entries, uploads)
}

func (s *ScopedStore) checkMissing(ctx context.Context, client *ent.Client, account, name string) error {
	_, err := s.stat(ctx, client, account, name)
	switch {
	case err == nil:
		return fs.ErrExist
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

func (s *ScopedStore) SetMetadata(ctx context.Context, account, name string, mode *fs.FileMode, modified *time.Time) error {
	name, err := s.mutableTree(name)
	if err != nil {
		return err
	}
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		entry, err := s.findFile(ctx, tx.Client(), account, name)
		if err != nil {
			return err
		}
		oldMode, oldModified := entry.Mode, entry.Modified.UnixMilli()
		if mode != nil {
			entry.Mode = (entry.Mode &^ fs.ModePerm) | mode.Perm()
		}
		if modified != nil {
			entry.Modified = *modified
		}
		changed := entry.Mode != oldMode || entry.Modified.UnixMilli() != oldModified
		return s.overwriteFile(ctx, tx, entry, entry.header, changed)
	})
}

func (s *ScopedStore) Copy(ctx context.Context, account, from, to string) error {
	from, err := s.mutableTree(from)
	if err != nil {
		return err
	}
	to, err = s.mutableTree(to)
	if err != nil {
		return err
	}
	if from == to || strings.HasPrefix(to, from+"/") {
		return fs.ErrInvalid
	}
	return s.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error { return s.copyTree(ctx, tx, account, from, to, uploads) })
}

func (s *ScopedStore) copyTree(ctx context.Context, tx *ent.Tx, account, from, to string, uploads *[]string) error {
	client := tx.Client()
	if err := s.isDirectory(ctx, client, account, path.Dir(to)); err != nil {
		return err
	}
	if err := s.checkMissing(ctx, client, account, to); err != nil {
		return err
	}
	entries, err := s.moveEntries(ctx, client, account, from, to)
	if err != nil {
		return err
	}
	return s.copyEntries(ctx, tx, account, entries, uploads)
}

func (s *ScopedStore) copyEntries(ctx context.Context, tx *ent.Tx, account string, entries []fileEntry, uploads *[]string) error {
	now := time.Now()
	var size int64
	for i := range entries {
		size += entries[i].Size
		entries[i].Modified = now
		if s.kind == Space {
			entries[i].originConversationID, entries[i].originConversationTitle = "", ""
			entries[i].librarySource, entries[i].createdAt = "created", now.UnixMilli()
		}
	}
	if err := s.checkQuota(ctx, tx.Client(), account, size, now.UnixMilli()); err != nil {
		return err
	}
	if err := s.createFiles(ctx, tx, account, entries); err != nil {
		return err
	}
	if err := s.recordSharedTreeActivity(ctx, tx, entries); err != nil {
		return err
	}
	return s.syncMovedTitles(ctx, tx, account, entries, uploads)
}

func (s *ScopedStore) moveEntries(ctx context.Context, client *ent.Client, account, from, to string) ([]fileEntry, error) {
	entries, err := s.subtreeFiles(ctx, client, account, from)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 || entries[0].Path != from {
		return nil, fs.ErrNotExist
	}
	for i := range entries {
		entry := &entries[i]
		entry.oldPath = entry.Path
		entry.Path = to + strings.TrimPrefix(entry.Path, from)
		if len(entry.Path) > 4096 {
			return nil, fs.ErrInvalid
		}
	}
	return entries, nil
}

type fileSearchCursor struct {
	Key      string
	Modified int64
	Path     []byte
}

func (s *ScopedStore) SearchFiles(ctx context.Context, account, root, term, cursor string, limit int) ([]Entry, string, error) {
	term = strings.TrimSpace(term)
	paged := limit != 0 || cursor != ""
	if term == "" && !paged {
		entries, err := s.List(ctx, account, root)
		return entries, "", err
	}
	if len(term) > s.values().Limits().SearchBytes || limit < 0 || limit > 500 {
		return nil, "", fs.ErrInvalid
	}
	if limit == 0 {
		limit = 500
	}
	root, err := s.clean(root)
	if err != nil {
		return nil, "", err
	}
	prefix := strings.TrimSuffix(root, "/") + "/"
	term = asciiLower(term)
	// search_path stores normalized UTF-8. Exclude the root before matching
	// so a term in the project name does not fetch every file below it.
	offset := utf8.RuneCountInString(strings.ToValidUTF8(prefix, "�")) + 1
	needle := strings.ToLower(term)
	scope := strings.Join([]string{account, string(s.kind), s.conversation, root, term}, "\x00")
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(scope)))
	var after fileSearchCursor
	if cursor != "" {
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(data, &after) != nil || after.Key != key || len(after.Path) == 0 {
			return nil, "", fs.ErrInvalid
		}
	}
	target := limit + 1
	var entries []Entry
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		order := []file.OrderOption{ent.Desc(file.FieldModifiedAt), ent.Asc(file.FieldPath)}
		batch := target
		var children func(*sql.Selector)
		if term == "" {
			var err error
			children, err = s.directoryChildren(ctx, client, account, root)
			if err != nil {
				return err
			}
			order = order[1:]
		}
		for {
			filter := func(selector *sql.Selector) {
				column := selector.C(file.FieldPath)
				if term == "" {
					children(selector)
					if len(after.Path) != 0 {
						selector.Where(sql.GT(column, after.Path))
					}
					return
				}
				selector.Where(pathRange(column, prefix))
				if utf8.ValidString(term) && !strings.ContainsRune(term, 0) {
					selector.Where(sql.P(func(b *sql.Builder) {
						if selector.Dialect() == dialect.Postgres {
							b.WriteString("strpos(")
						} else {
							b.WriteString("instr(")
						}
						b.WriteString("substr(").Ident(selector.C(file.FieldSearchPath)).WriteString(", ").
							Arg(offset).WriteString("), ").Arg(needle).WriteString(") > 0")
					}))
				}
				if len(after.Path) != 0 {
					updated := selector.C(file.FieldModifiedAt)
					selector.Where(sql.Or(sql.LT(updated, after.Modified),
						sql.And(sql.EQ(updated, after.Modified), sql.GT(column, after.Path))))
				}
			}
			files, err := s.nodes(client, account).Where(filter).Order(order...).Limit(batch).WithBlob().
				Select(file.FieldPublicID, file.FieldPath, file.FieldMode, file.FieldModifiedAt,
					file.FieldDigest, file.FieldMeta, file.FieldMetaRevision, file.FieldOkfHeader, file.FieldMediaClass).All(ctx)
			if err != nil {
				return err
			}
			for _, item := range files {
				// Preserve byte paths and ASCII-only case folding after the SQL prefilter.
				name := string(item.Path)
				if term != "" && !strings.Contains(asciiLower(strings.TrimPrefix(name, prefix)), term) {
					continue
				}
				entries = append(entries, s.entryView(nodeEntry(item)))
				if len(entries) == target {
					return nil
				}
			}
			if len(files) < batch {
				return nil
			}
			last := files[len(files)-1]
			after = fileSearchCursor{Modified: last.ModifiedAt, Path: last.Path}
			batch = max(batch, fileBatchSize)
		}
	})
	if err != nil || len(entries) <= limit {
		return entries, "", err
	}
	last := entries[limit-1]
	data, err := json.Marshal(fileSearchCursor{Key: key, Modified: last.Modified.UnixMilli(), Path: []byte(last.Path)})
	return entries[:limit], base64.RawURLEncoding.EncodeToString(data), err
}

// Ordinary paths are byte strings. Match ASCII case without altering other bytes.
func asciiLower(value string) string {
	first := strings.IndexAny(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if first < 0 {
		return value
	}
	lowered := []byte(value)
	for i := first; i < len(lowered); i++ {
		if lowered[i] >= 'A' && lowered[i] <= 'Z' {
			lowered[i] += 'a' - 'A'
		}
	}
	return string(lowered)
}

func (s *Store) Usage(ctx context.Context, account string) (int64, error) {
	var used int64
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		var err error
		used, err = storageUsage(ctx, tx.Client(), account, time.Now().UnixMilli())
		return err
	})
	return used, err
}

func (s *storage) checkQuota(ctx context.Context, client *ent.Client, account string, delta, now int64) error {
	if delta <= 0 {
		return nil
	}
	rights, err := billing.ResolveRights(ctx, client, account, now)
	if err != nil {
		return err
	}
	if rights.StorageDisabled {
		return ErrQuota
	}
	if rights.StorageBytes == 0 {
		return nil
	}
	used, err := storageUsage(ctx, client, account, now)
	if err != nil {
		return err
	}
	if delta > rights.StorageBytes-used {
		return ErrQuota
	}
	return nil
}
