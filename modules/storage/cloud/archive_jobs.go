package blob

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/archivejob"
	"clara/pkg/util/id"
)

type archiveRuntime struct {
	transfer sync.Mutex
	incoming map[string]map[context.Context]context.CancelFunc
	mu       sync.Mutex
	cancel   map[string]context.CancelFunc
	readers  map[string]int
}
type ArchiveRequest struct {
	Operation string   `json:"operation"`
	Target    string   `json:"target"`
	IDs       []string `json:"ids"`
	Name      string   `json:"name"`
	Size      int64    `json:"size"`
}

var (
	ErrZipSize     = errors.New("zip_size_limit")
	ErrZipExpanded = errors.New("zip_expanded_limit")
	ErrZipEntries  = errors.New("zip_entry_limit")
	ErrZipChanged  = errors.New("zip_target_changed")
)

func (s *Store) archiveDir(key string) string {
	return filepath.Join(s.config.DataRoot, "archives", key)
}
func archiveKey(key string) string { return ".transfers/archives/" + key + ".zip" }
func (s *Store) archiveTTL() time.Duration {
	if s.config.BlobGrace > 0 {
		return s.config.BlobGrace
	}
	return 24 * time.Hour
}

func (s *Store) Archive(ctx context.Context, account, key string) (*ent.ArchiveJob, error) {
	row, err := s.db.ArchiveJob.Query().Where(archivejob.IDEQ(key), archivejob.AccountIDEQ(account)).Only(ctx)
	return row, fileError(err)
}
func (s *Store) Archives(ctx context.Context, account, cursor string) ([]*ent.ArchiveJob, error) {
	q := s.db.ArchiveJob.Query().Where(archivejob.AccountIDEQ(account), archivejob.Cleared(false))
	if cursor != "" {
		q.Where(archivejob.IDLT(cursor))
	}
	return q.Order(ent.Desc(archivejob.FieldID)).Limit(51).All(ctx)
}

func (s *Store) ClearArchiveHistory(ctx context.Context, account string) (int, error) {
	return s.db.ArchiveJob.Update().Where(
		archivejob.AccountIDEQ(account), archivejob.Cleared(false),
		archivejob.StateIn("done", "failed", "cancelled"),
	).SetCleared(true).Save(ctx)
}

func (s *Store) CreateArchive(ctx context.Context, actor string, req ArchiveRequest) (*ent.ArchiveJob, error) {
	state := "queued"
	var source archiveSource
	switch req.Operation {
	case "export":
		if len(req.IDs) == 0 {
			return nil, fs.ErrInvalid
		}
	case "extract":
		if len(req.IDs) != 1 {
			return nil, fs.ErrInvalid
		}
		item, err := s.LibraryEntry(ctx, actor, req.IDs[0])
		if err != nil {
			return nil, err
		}
		if !item.isZIP() {
			return nil, fs.ErrInvalid
		}
		if err := s.LibraryActions(ctx, actor, &item); err != nil {
			return nil, err
		}
		if !item.CanExtract {
			return nil, fs.ErrPermission
		}
		content, err := s.LibraryContent(ctx, actor, item.ID)
		if err != nil {
			return nil, err
		}
		source = archiveSource{ID: item.ID, Revision: content.Revision}
		req.Target, req.Name, req.Size = item.ParentID, item.Name, content.Size
	case "import", "skill":
		if req.Size <= 0 {
			return nil, fs.ErrInvalid
		}
		if _, err := s.LibraryFolder(ctx, actor, req.Target); err != nil {
			return nil, err
		}
		state = "uploading"
	default:
		return nil, fs.ErrInvalid
	}
	if limit := s.Limits().ZipBytes; req.Operation != "export" && limit > 0 && req.Size > limit {
		return nil, ErrZipSize
	}
	key := id.New("archive")
	dir := s.archiveDir(key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	created := false
	defer func() {
		if !created {
			_ = os.RemoveAll(dir)
		}
	}()
	if req.Operation == "extract" {
		data, err := json.Marshal(source)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "source.json"), data, 0600); err != nil {
			return nil, err
		}
	}
	if req.Operation == "export" {
		out, err := os.Create(filepath.Join(dir, "selection"))
		if err != nil {
			return nil, err
		}
		enc := json.NewEncoder(out)
		for _, item := range req.IDs {
			if err = enc.Encode(item); err != nil {
				break
			}
		}
		if err = errors.Join(err, out.Close()); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	job, err := s.db.ArchiveJob.Create().SetID(key).SetAccountID(actor).SetOperation(req.Operation).SetState(state).SetName(req.Name).SetTarget(req.Target).SetBytes(req.Size).SetCreatedAt(now.UnixMilli()).SetUpdatedAt(now.UnixMilli()).SetExpiresAt(now.Add(s.archiveTTL()).UnixMilli()).Save(ctx)
	created = err == nil
	return job, err
}

func (s *Store) checkArchivePart(ctx context.Context, actor, key string, offset, size int64) (*ent.ArchiveJob, error) {
	job, err := s.Archive(ctx, actor, key)
	if err != nil {
		return nil, err
	}
	if job.State != "uploading" || offset != job.Processed || size <= 0 || size > job.Bytes-offset {
		return nil, ErrVersionConflict
	}
	if l := s.Limits().ZipBytes; l > 0 && job.Bytes > l {
		return nil, ErrZipSize
	}
	return job, nil
}

// Only the local commit needs exclusive access. A slow client must not block
// other uploads, cancellation or cleanup of unrelated jobs.
func (s *Store) AppendArchive(ctx context.Context, actor, key string, offset, size int64, body io.Reader) (*ent.ArchiveJob, error) {
	a := &s.archives
	a.transfer.Lock()
	job, err := s.checkArchivePart(ctx, actor, key, offset, size)
	if err == nil && job.ExpiresAt <= time.Now().UnixMilli() {
		err = fs.ErrNotExist
	}
	if err != nil {
		a.transfer.Unlock()
		return nil, err
	}
	if a.incoming == nil {
		a.incoming = make(map[string]map[context.Context]context.CancelFunc)
	}
	if a.incoming[key] == nil {
		a.incoming[key] = make(map[context.Context]context.CancelFunc)
	}
	ctx, cancel := context.WithCancel(ctx)
	a.incoming[key][ctx] = cancel
	a.transfer.Unlock()
	defer cancel()
	part, err := s.receivePart(ctx, key, size, body)
	a.transfer.Lock()
	defer a.transfer.Unlock()
	delete(a.incoming[key], ctx)
	if len(a.incoming[key]) == 0 {
		delete(a.incoming, key)
	}
	if err != nil {
		return nil, err
	}
	defer os.Remove(part.Name())
	defer part.Close()
	job, err = s.checkArchivePart(ctx, actor, key, offset, size)
	if err != nil {
		return nil, err
	}
	name := filepath.Join(s.archiveDir(key), "source.zip")
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if _, err = file.Seek(offset, io.SeekStart); err == nil {
		_, err = io.CopyN(file, part, size)
	}
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	now := time.Now()
	next := offset + size
	u := s.db.ArchiveJob.UpdateOneID(key).Where(archivejob.AccountIDEQ(actor), archivejob.StateEQ("uploading"), archivejob.ProcessedEQ(offset)).SetUpdatedAt(now.UnixMilli()).SetExpiresAt(now.Add(s.archiveTTL()).UnixMilli()).SetProcessed(next)
	if next == job.Bytes {
		u.SetState("queued").SetProcessed(0)
	}
	return u.Save(ctx)
}

func (s *Store) receivePart(ctx context.Context, key string, size int64, body io.Reader) (*os.File, error) {
	file, err := os.CreateTemp(s.archiveDir(key), "part-*")
	if err != nil {
		return nil, err
	}
	if closer, ok := body.(io.ReadCloser); ok {
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { defer close(done); _ = closer.Close() })
		defer func() {
			if !stop() {
				<-done
			}
		}()
	}
	// CopyN discards a read error delivered with the last requested byte.
	n, err := io.Copy(file, io.LimitReader(contextReader{ctx, body}, size))
	if err == nil && n != size {
		err = io.EOF
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		file.Close()
		os.Remove(file.Name())
		return nil, err
	}
	return file, nil
}

func (s *Store) ChangeArchive(ctx context.Context, actor, key, action string) (*ent.ArchiveJob, error) {
	s.archives.transfer.Lock()
	defer s.archives.transfer.Unlock()
	job, err := s.Archive(ctx, actor, key)
	if err != nil {
		return nil, err
	}
	u := s.db.ArchiveJob.UpdateOneID(key).Where(archivejob.StateEQ(job.State)).SetUpdatedAt(time.Now().UnixMilli())
	switch action {
	case "skip", "overwrite", "rename":
		if job.State != "waiting" {
			return nil, ErrVersionConflict
		}
		u.SetPolicy(action).SetState("queued")
	case "retry":
		if job.State != "failed" {
			return nil, ErrVersionConflict
		}
		u.SetState("queued").SetCleared(false).SetPolicy("").SetReason("").SetProcessed(0).SetConflicts(0)
	case "cancel":
		if job.State == "done" || job.State == "cancelled" || job.State == "failed" {
			return job, nil
		}
		u = s.db.ArchiveJob.UpdateOneID(key).SetUpdatedAt(time.Now().UnixMilli())
		s.archives.mu.Lock()
		if stop := s.archives.cancel[key]; stop != nil {
			stop()
		}
		s.archives.mu.Unlock()
		u.Where(archivejob.StateNEQ("done")).SetState("cancelled").SetExpiresAt(time.Now().UnixMilli())
	default:
		return nil, fs.ErrInvalid
	}
	row, err := u.Save(ctx)
	if err == nil && action == "cancel" {
		for _, cancel := range s.archives.incoming[key] {
			cancel()
		}
	}
	if ent.IsNotFound(err) {
		return s.Archive(ctx, actor, key)
	}
	return row, err
}

func (s *Store) RunArchives(ctx context.Context, log *slog.Logger) {
	// The process holds the data directory lock. A committed import and its
	// successful state always survive a restart together.
	if _, err := s.db.ArchiveJob.Update().Where(archivejob.StateEQ("running")).SetState("queued").Save(ctx); err != nil {
		log.Error("archive recovery", "error", err)
	}
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	maintenance := time.NewTicker(time.Minute)
	defer maintenance.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-maintenance.C:
			if err := s.CleanArchives(ctx, time.Now()); err != nil {
				log.Error("archive cleanup", "error", err)
			}
		default:
		}
		job, err := s.db.ArchiveJob.Query().Where(archivejob.StateEQ("queued")).Order(ent.Asc(archivejob.FieldUpdatedAt)).First(ctx)
		if err == nil {
			if err = s.runArchive(ctx, job); err != nil && ctx.Err() == nil {
				log.Error("archive job", "job", job.ID, "error", err)
			}
			continue
		}
		if !ent.IsNotFound(err) && ctx.Err() == nil {
			log.Error("archive queue", "error", err)
		}
		select {
		case <-poll.C:
		case <-ctx.Done():
			return
		}
	}
}
func (s *Store) runArchive(parent context.Context, job *ent.ArchiveJob) error {
	ctx, cancel := context.WithCancel(parent)
	s.archives.mu.Lock()
	if s.archives.cancel == nil {
		s.archives.cancel = map[string]context.CancelFunc{}
	}
	s.archives.cancel[job.ID] = cancel
	s.archives.mu.Unlock()
	defer func() { cancel(); s.archives.mu.Lock(); delete(s.archives.cancel, job.ID); s.archives.mu.Unlock() }()
	if err := s.db.ArchiveJob.UpdateOneID(job.ID).Where(archivejob.StateEQ("queued")).SetState("running").SetProcessed(0).SetUpdatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		return err
	}
	task := archiveTask{Store: s, job: job, dir: s.archiveDir(job.ID), limits: s.Limits()}
	err := task.execute(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	reason := "zip_failed"
	for _, e := range []error{ErrZipEntries, ErrZipExpanded, ErrZipSize, ErrZipChanged} {
		if errors.Is(err, e) {
			reason = e.Error()
		}
	}
	var size *FileSizeError
	switch {
	case errors.Is(err, ErrQuota):
		reason = "quota_exceeded"
	case errors.Is(err, fs.ErrPermission):
		reason = "permission_denied"
	case errors.As(err, &size):
		reason = "file_size_limit"
	case errors.Is(err, fs.ErrInvalid), errors.Is(err, zip.ErrFormat), errors.Is(err, zip.ErrChecksum):
		reason = "zip_invalid"
	}
	if _, e := s.db.ArchiveJob.Update().Where(archivejob.IDEQ(job.ID), archivejob.StateEQ("running")).SetReason(reason).SetState("failed").SetExpiresAt(time.Now().Add(s.archiveTTL()).UnixMilli()).Save(parent); e != nil {
		return errors.Join(err, e)
	}
	return err
}

func (s *Store) CleanArchives(ctx context.Context, now time.Time) error {
	// Reap expired results only. An unanswered decision keeps its upload alive.
	s.archives.transfer.Lock()
	defer s.archives.transfer.Unlock()
	rows, err := s.db.ArchiveJob.Query().Where(archivejob.StateIn("done", "cancelled", "failed", "uploading"), archivejob.ExpiresAtLTE(now.UnixMilli())).Limit(100).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if s.archiveBusy(row.ID) {
			continue
		}
		if err := s.removeArchiveCache(ctx, row.ID); err != nil {
			return err
		}
		if _, err := s.db.ArchiveJob.Delete().Where(archivejob.IDEQ(row.ID), archivejob.StateEQ(row.State)).Exec(ctx); err != nil {
			return err
		}
	}
	return s.cleanOrphanArchives(ctx, now.Add(-s.archiveTTL()))
}

func (s *Store) archiveBusy(key string) bool {
	s.archives.mu.Lock()
	defer s.archives.mu.Unlock()
	return len(s.archives.incoming[key]) > 0 || s.archives.readers[key] > 0 || s.archives.cancel[key] != nil
}

func (s *Store) removeArchiveCache(ctx context.Context, key string) error {
	if remote, ok := s.backend.(objectStore); ok {
		if err := s.abortParts(ctx, remote, key); err != nil {
			return err
		}
		if err := remote.remove(ctx, archiveKey(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.RemoveAll(s.archiveDir(key))
}

// Deleting an account cascades to its jobs. Keep the on-disk upload state
// until the corresponding multipart upload and object have been removed.
func (s *Store) cleanOrphanArchives(ctx context.Context, before time.Time) error {
	root, err := os.Open(s.archiveDir(""))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	for {
		entries, err := root.ReadDir(100)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var keys []string
		for _, entry := range entries {
			if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "archive_") {
				continue
			}
			info, err := entry.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if info.ModTime().Before(before) {
				keys = append(keys, entry.Name())
			}
		}
		if len(keys) == 0 {
			continue
		}
		active, err := s.db.ArchiveJob.Query().Where(archivejob.IDIn(keys...)).IDs(ctx)
		if err != nil {
			return err
		}
		live := make(map[string]bool, len(active))
		for _, key := range active {
			live[key] = true
		}
		for _, key := range keys {
			if !live[key] && !s.archiveBusy(key) {
				if err := s.removeArchiveCache(ctx, key); err != nil {
					return err
				}
			}
		}
	}
}

func (s *Store) ArchiveDownload(ctx context.Context, actor, key, disposition string, expires time.Time, visit func(string, *os.File, io.ReadCloser, *ent.ArchiveJob) error) error {
	s.archives.mu.Lock()
	if s.archives.readers == nil {
		s.archives.readers = map[string]int{}
	}
	s.archives.readers[key]++
	s.archives.mu.Unlock()
	defer func() {
		s.archives.mu.Lock()
		s.archives.readers[key]--
		if s.archives.readers[key] == 0 {
			delete(s.archives.readers, key)
		}
		s.archives.mu.Unlock()
	}()
	s.archives.transfer.Lock()
	job, err := s.Archive(ctx, actor, key)
	s.archives.transfer.Unlock()
	if err != nil {
		return err
	}
	if job.State != "done" || job.Operation != "export" || job.ExpiresAt <= time.Now().UnixMilli() {
		return fs.ErrNotExist
	}
	if remote, ok := s.backend.(objectStore); ok {
		if s.config.S3DownloadMode == "redirect" {
			url, err := s.signDownload(remote, remote.objectKey(archiveKey(key)), "application/zip", disposition, minTime(expires, time.UnixMilli(job.ExpiresAt)))
			if err != nil {
				return err
			}
			if url != "" {
				return visit(url, nil, nil, job)
			}
		}
		r, err := remote.open(ctx, archiveKey(key))
		if err != nil {
			return err
		}
		defer r.Close()
		return visit("", nil, r, job)
	}
	f, err := os.Open(filepath.Join(s.archiveDir(key), "output.zip"))
	if err != nil {
		return err
	}
	defer f.Close()
	return visit("", f, nil, job)
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
