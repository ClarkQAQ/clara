package blob

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/blobtransfer"
	"entgo.io/ent/dialect"
)

const (
	transferUpload = "upload"
	transferPublic = "public"
)

type UploadGrant struct {
	ID, URL   string
	Headers   http.Header
	ExpiresAt time.Time
}

type UploadSession struct {
	ID, Account, Target string
	Size, Progress      int64
	Completed           bool
	Revision            string
}

type uploadBody struct {
	io.ReadCloser
	key, etag string
	size      int64
	remaining int64
	progress  func() error
	done      bool
}

func (r *uploadBody) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	var n int
	var err error
	if r.remaining > 0 {
		n, err = r.ReadCloser.Read(p[:min(int64(len(p)), r.remaining)])
		r.remaining -= int64(n)
		if n > 0 && r.progress != nil {
			if renewErr := r.progress(); renewErr != nil {
				return n, renewErr
			}
		}
	}
	if errors.Is(err, io.EOF) && r.remaining != 0 {
		return n, io.ErrUnexpectedEOF
	}
	if err != nil || r.remaining != 0 {
		return n, err
	}
	var extra [1]byte
	_, err = io.ReadFull(r.ReadCloser, extra[:])
	if err == nil {
		return n, fs.ErrInvalid
	}
	r.done = true
	return n, err
}

type uploadCompletionKey struct{}

type uploadCompletion struct {
	session  UploadSession
	applied  bool
	revision string
}

func (s *Store) UploadMode() string {
	if store, ok := s.backend.(objectStore); ok && s.config.S3UploadMode == "presigned" &&
		!unsafeBrowserObjectKey(store.objectKey(".transfers/upload")) {
		return "presigned"
	}
	return "relay"
}

func (s *storage) presignTTL() time.Duration {
	if s.config.S3PresignTTL > 0 {
		return s.config.S3PresignTTL
	}
	return 5 * time.Minute
}

func (s *Store) BeginUpload(ctx context.Context, account, target string, size int64) (UploadGrant, error) {
	store, ok := s.backend.(objectStore)
	if !ok || s.UploadMode() != "presigned" || size < 0 || size > s.MaxUploadBytes() {
		return UploadGrant{}, fs.ErrInvalid
	}
	now := time.Now().UTC().Truncate(time.Second)
	id := rand.Text()
	key := store.objectKey(".transfers/upload/" + id)
	headers := http.Header{
		"Content-Length": {strconv.FormatInt(size, 10)},
		"If-None-Match":  {"*"},
	}
	ttl := s.presignTTL()
	expires := now.Add(ttl)
	address, err := store.presign(http.MethodPut, key, headers, nil, ttl, now)
	if err != nil {
		return UploadGrant{}, err
	}
	err = s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		return tx.BlobTransfer.Create().SetID(id).SetKind(transferUpload).SetAccountID(account).
			SetBucket(s.config.S3Bucket).SetObjectKey(key).SetTarget(target).SetSize(size).
			SetExpiresAt(expires.UnixMilli()).SetCleanupAt(s.uploadCleanup(expires)).Exec(ctx)
	})
	if err != nil {
		return UploadGrant{}, err
	}
	headers.Del("Content-Length")
	return UploadGrant{ID: id, URL: address, Headers: headers, ExpiresAt: expires}, nil
}

// A signature authorizes starting the PUT. Allow one idle interval for
// new bytes and a separate request interval to report or confirm them.
func (s *storage) uploadCleanup(now time.Time) int64 {
	limits := s.settings.Limits()
	return now.Add(limits.UploadIdleTimeout).Add(limits.HTTPTimeout).UnixMilli()
}

func (s *Store) uploadRow(ctx context.Context, account, id string) (*ent.BlobTransfer, error) {
	row, err := s.db.BlobTransfer.Query().Where(blobtransfer.IDEQ(id), blobtransfer.AccountIDEQ(account),
		blobtransfer.KindEQ(transferUpload), blobtransfer.CleanupAtGT(time.Now().UnixMilli())).Only(ctx)
	if err != nil {
		return nil, fileError(err)
	}
	if !row.Completed && row.Bucket != s.config.S3Bucket {
		return nil, fs.ErrNotExist
	}
	return row, nil
}

func uploadSession(row *ent.BlobTransfer) UploadSession {
	return UploadSession{ID: row.ID, Account: row.AccountID, Target: row.Target, Size: row.Size,
		Progress: row.ProgressBytes, Completed: row.Completed, Revision: row.Revision}
}

func (s *Store) UploadStatus(ctx context.Context, account, id string) (UploadSession, error) {
	row, err := s.uploadRow(ctx, account, id)
	if err != nil {
		return UploadSession{}, err
	}
	return uploadSession(row), nil
}

// Serialize confirmation and progress with cleanup's conditional claim.
func (s *storage) lockUpload(ctx context.Context, tx *ent.Tx, account, id string) (*ent.BlobTransfer, error) {
	query := tx.BlobTransfer.Query().Where(blobtransfer.IDEQ(id), blobtransfer.AccountIDEQ(account),
		blobtransfer.KindEQ(transferUpload), blobtransfer.CleanupAtGT(time.Now().UnixMilli()))
	if s.db.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	return query.Only(ctx)
}

// ReportUploadProgress never extends a signed URL. Only a strictly increasing
// count within this upload's declared size can extend its confirmation window.
func (s *Store) ReportUploadProgress(ctx context.Context, account, id string, received int64) error {
	return s.updateUploadProgress(ctx, account, id, received, false)
}

// RenewUpload supports clients that cannot report byte counts. It never
// changes the measured byte count, signed URL or completion state.
func (s *Store) RenewUpload(ctx context.Context, account, id string) error {
	return s.updateUploadProgress(ctx, account, id, 0, true)
}

func (s *Store) updateUploadProgress(ctx context.Context, account, id string, received int64, heartbeat bool) error {
	if received < 0 {
		return fs.ErrInvalid
	}
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		now := time.Now()
		row, err := s.lockUpload(ctx, tx, account, id)
		if err != nil {
			return fileError(err)
		}
		if received > row.Size {
			return fs.ErrInvalid
		}
		if heartbeat && !row.Completed {
			return tx.BlobTransfer.UpdateOneID(id).SetCleanupAt(max(row.CleanupAt, s.uploadCleanup(now))).Exec(ctx)
		}
		if row.Completed || received <= row.ProgressBytes {
			return nil
		}
		return tx.BlobTransfer.UpdateOneID(id).SetProgressBytes(received).
			SetCleanupAt(max(row.CleanupAt, s.uploadCleanup(now))).Exec(ctx)
	})
}

func (s *Store) OpenUpload(ctx context.Context, account, id string) (UploadSession, io.ReadCloser, error) {
	store, ok := s.backend.(objectStore)
	if !ok {
		return UploadSession{}, nil, fs.ErrNotExist
	}
	row, err := s.uploadRow(ctx, account, id)
	if err != nil {
		return UploadSession{}, nil, err
	}
	session := uploadSession(row)
	if session.Completed {
		return session, nil, nil
	}

	// Validation can outlive the original PUT. Only keep it alive while
	// consuming bytes, and avoid a database write on every read.
	renew := func() error {
		now := time.Now()
		if row.CleanupAt > now.Add(s.Limits().HTTPTimeout).UnixMilli() {
			return nil
		}
		row.CleanupAt = s.uploadCleanup(now)
		return s.db.BlobTransfer.Update().Where(blobtransfer.IDEQ(id), blobtransfer.CompletedEQ(false),
			blobtransfer.CleanupAtGT(now.UnixMilli()), blobtransfer.CleanupAtLT(row.CleanupAt)).SetCleanupAt(row.CleanupAt).Exec(ctx)
	}
	resp, err := store.getObject(ctx, row.ObjectKey)
	if err != nil {
		return UploadSession{}, nil, err
	}
	etag := resp.Header.Get("ETag")
	if (resp.ContentLength >= 0 && resp.ContentLength != row.Size) || etag == "" {
		_ = resp.Body.Close()
		return UploadSession{}, nil, fs.ErrInvalid
	}
	return session, &uploadBody{ReadCloser: resp.Body, key: row.ObjectKey, etag: etag, size: row.Size, remaining: row.Size, progress: renew}, nil
}

func (s *Store) CompleteUpload(ctx context.Context, session UploadSession, run func(context.Context) (string, error)) (string, error) {
	if session.Completed {
		return session.Revision, nil
	}
	completion := &uploadCompletion{session: session}
	_, err := run(context.WithValue(ctx, uploadCompletionKey{}, completion))
	if err != nil {
		row, lookupErr := s.db.BlobTransfer.Query().Where(blobtransfer.IDEQ(session.ID),
			blobtransfer.AccountIDEQ(session.Account), blobtransfer.CompletedEQ(true)).Only(ctx)
		if lookupErr == nil {
			return row.Revision, nil
		}
		return "", err
	}
	if !completion.applied {
		return "", errors.New("upload completed without a file transaction")
	}
	return completion.revision, nil
}

func setUploadRevision(ctx context.Context, revision string) {
	if completion, ok := ctx.Value(uploadCompletionKey{}).(*uploadCompletion); ok {
		completion.revision = revision
	}
}

func (s *storage) publishUpload(ctx context.Context, tx *ent.Tx, account string, run func() error) error {
	completion, ok := ctx.Value(uploadCompletionKey{}).(*uploadCompletion)
	if !ok {
		return run()
	}
	if account != completion.session.Account {
		return fs.ErrPermission
	}
	row, err := s.lockUpload(ctx, tx, account, completion.session.ID)
	if err != nil {
		return fileError(err)
	}
	if row.Completed {
		completion.applied, completion.revision = true, row.Revision
		return nil
	}
	if err := run(); err != nil {
		return err
	}
	if err := tx.BlobTransfer.UpdateOneID(row.ID).SetCompleted(true).SetRevision(completion.revision).SetProgressBytes(row.Size).SetCleanupAt(max(row.CleanupAt, s.uploadCleanup(time.Now()))).Exec(ctx); err != nil {
		return err
	}
	completion.applied = true
	return nil
}

func (s *Store) DownloadRedirect(ctx context.Context, content DownloadContent, contentType, disposition string, expiresAt time.Time, public bool) (string, error) {
	store, ok := s.backend.(objectStore)
	if !ok || s.config.S3DownloadMode != "redirect" || content.empty {
		return "", nil
	}
	key := store.objectKey(content.Revision)
	if unsafeBrowserObjectKey(key) {
		return "", nil
	}
	if s.config.S3CDNURL != "" && !s.config.S3CDNSigned && public {
		return s.publicDownload(ctx, store, content, key, contentType, disposition, expiresAt)
	}
	return s.signDownload(store, key, contentType, disposition, expiresAt)
}

func unsafeBrowserObjectKey(key string) bool {
	for component := range strings.SplitSeq(key, "/") {
		if component == "." || component == ".." {
			return true
		}
	}
	return false
}

func (s *Store) signDownload(store objectStore, key, contentType, disposition string, expiresAt time.Time) (string, error) {
	now := time.Now().UTC().Truncate(time.Second)
	ttl := min(s.presignTTL(), expiresAt.Sub(now)).Truncate(time.Second)
	if ttl <= 0 {
		return "", nil
	}
	query := url.Values{
		"response-content-type":  {contentType},
		"response-cache-control": {"private, no-store"},
	}
	if disposition != "" {
		query.Set("response-content-disposition", disposition)
	}
	return store.presignDownload(key, query, ttl, now, s.config.S3CDNSigned)
}

func (s *Store) publicDownload(ctx context.Context, store objectStore, content DownloadContent, sourceKey, contentType, disposition string, expiresAt time.Time) (string, error) {
	info, err := store.headObject(ctx, sourceKey)
	if err != nil {
		return "", err
	}
	etag := info.Get("ETag")
	if etag == "" || info.Get("Content-Length") != strconv.FormatInt(content.Size, 10) {
		return "", errors.New("invalid public download source metadata")
	}
	id := rand.Text()
	key := "downloads/" + id
	if err := s.db.BlobTransfer.Create().SetID(id).SetKind(transferPublic).SetBucket(s.config.S3CDNPublicBucket).SetObjectKey(key).
		SetExpiresAt(expiresAt.UnixMilli()).SetCleanupAt(expiresAt.Add(time.Minute).UnixMilli()).Exec(ctx); err != nil {
		return "", err
	}
	headers := http.Header{
		"Content-Type": {contentType}, "Content-Disposition": {disposition},
		"Cache-Control": {"no-store"},
	}
	if err := store.copyAcrossBuckets(ctx, s.config.S3CDNPublicBucket, key, sourceKey, etag, headers); err != nil {
		return "", err
	}
	return store.cdnURL(key)
}

func (s *Store) CleanTransfers(ctx context.Context, now time.Time) error {
	store, ok := s.backend.(objectStore)
	if !ok {
		return nil
	}
	rows, err := s.db.BlobTransfer.Query().Where(blobtransfer.CleanupAtLTE(now.UnixMilli())).
		Order(ent.Asc(blobtransfer.FieldCleanupAt)).Limit(256).All(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, row := range rows {
		// Claim only still-expired rows. Zero keeps failed deletes eligible
		// for the next sweep and prevents a late renewal during deletion.
		claimed, err := s.db.BlobTransfer.Update().Where(blobtransfer.IDEQ(row.ID), blobtransfer.CleanupAtLTE(now.UnixMilli())).SetCleanupAt(0).Save(ctx)
		if err != nil || claimed == 0 {
			failures = errors.Join(failures, err)
			continue
		}
		if err := store.removeFromBucket(ctx, row.Bucket, row.ObjectKey); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failures = errors.Join(failures, err)
			continue
		}
		_, err = s.db.BlobTransfer.Delete().Where(blobtransfer.IDEQ(row.ID)).Exec(ctx)
		failures = errors.Join(failures, err)
	}
	return failures
}
