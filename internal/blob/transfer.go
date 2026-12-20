package blob

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/blobtransfer"
)

const (
	transferUpload     = "upload"
	transferPublic     = "public"
	transferSelection  = "pack_selection"
	selectionBucket    = "virtual:pack_selection"
	uploadConfirmGrace = 10 * time.Minute
)

type UploadGrant struct {
	ID, URL   string
	Headers   http.Header
	ExpiresAt time.Time
}

type UploadSession struct {
	ID, Account, Target string
	Size                int64
	Completed           bool
	Revision            string
}

type uploadBody struct {
	io.ReadCloser
	key, etag string
	size      int64
	remaining int64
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
	if !ok || s.UploadMode() != "presigned" || size < 0 || size > max(s.MaxUploadBytes(), int64(s.values().Limits().TreeBytes)) {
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
			SetExpiresAt(expires.UnixMilli()).SetCleanupAt(expires.Add(uploadConfirmGrace).UnixMilli()).Exec(ctx)
	})
	if err != nil {
		return UploadGrant{}, err
	}
	headers.Del("Content-Length")
	return UploadGrant{ID: id, URL: address, Headers: headers, ExpiresAt: expires}, nil
}

func (s *Store) OpenUpload(ctx context.Context, account, id string) (UploadSession, io.ReadCloser, error) {
	store, ok := s.backend.(objectStore)
	if !ok {
		return UploadSession{}, nil, fs.ErrNotExist
	}
	row, err := s.db.BlobTransfer.Query().Where(blobtransfer.IDEQ(id), blobtransfer.AccountIDEQ(account),
		blobtransfer.KindEQ(transferUpload), blobtransfer.CleanupAtGT(time.Now().UnixMilli())).Only(ctx)
	if err != nil {
		return UploadSession{}, nil, fileError(err)
	}
	session := UploadSession{ID: id, Account: account, Target: row.Target, Size: row.Size, Completed: row.Completed, Revision: row.Revision}
	if row.Completed {
		return session, nil, nil
	}
	if row.Bucket != s.config.S3Bucket {
		return UploadSession{}, nil, fs.ErrNotExist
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
	return session, &uploadBody{ReadCloser: resp.Body, key: row.ObjectKey, etag: etag, size: row.Size, remaining: row.Size}, nil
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
	row, err := tx.BlobTransfer.Query().Where(blobtransfer.IDEQ(completion.session.ID), blobtransfer.AccountIDEQ(account),
		blobtransfer.KindEQ(transferUpload), blobtransfer.CleanupAtGT(time.Now().UnixMilli())).Only(ctx)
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
	if err := tx.BlobTransfer.UpdateOneID(row.ID).SetCompleted(true).SetRevision(completion.revision).Exec(ctx); err != nil {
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

// A selection has no backing object. The pack and revision identify its virtual archive.
func (s *Store) SavePackSelection(ctx context.Context, account, pack, revision string, ids []string, expiry time.Time) (string, error) {
	data, err := json.Marshal(ids)
	if err != nil {
		return "", err
	}
	key := rand.Text()
	err = s.db.BlobTransfer.Create().SetID(key).SetAccountID(account).SetKind(transferSelection).
		SetBucket(selectionBucket).SetObjectKey(pack).SetRevision(revision).SetTarget(string(data)).
		SetExpiresAt(expiry.UnixMilli()).SetCleanupAt(expiry.UnixMilli()).Exec(ctx)
	return key, err
}

func (s *Store) PackSelection(ctx context.Context, account, pack, revision, key string) ([]string, error) {
	row, err := s.db.BlobTransfer.Query().Where(
		blobtransfer.IDEQ(key), blobtransfer.AccountIDEQ(account), blobtransfer.KindEQ(transferSelection),
		blobtransfer.ObjectKeyEQ(pack), blobtransfer.RevisionEQ(revision), blobtransfer.ExpiresAtGT(time.Now().UnixMilli()),
	).Only(ctx)
	if err != nil {
		return nil, fileError(err)
	}
	var ids []string
	if err := json.Unmarshal([]byte(row.Target), &ids); err != nil || len(ids) == 0 {
		return nil, fs.ErrInvalid
	}
	return ids, nil
}

func (s *Store) CleanTransfers(ctx context.Context, now time.Time) error {
	if _, err := s.db.BlobTransfer.Delete().Where(blobtransfer.KindEQ(transferSelection), blobtransfer.CleanupAtLTE(now.UnixMilli())).Exec(ctx); err != nil {
		return err
	}
	store, ok := s.backend.(objectStore)
	if !ok {
		return nil
	}
	rows, err := s.db.BlobTransfer.Query().Where(blobtransfer.KindNEQ(transferSelection), blobtransfer.CleanupAtLTE(now.UnixMilli())).
		Order(ent.Asc(blobtransfer.FieldCleanupAt)).Limit(256).All(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, row := range rows {
		if err := store.removeFromBucket(ctx, row.Bucket, row.ObjectKey); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failures = errors.Join(failures, err)
			continue
		}
		_, err := s.db.BlobTransfer.Delete().Where(blobtransfer.IDEQ(row.ID)).Exec(ctx)
		failures = errors.Join(failures, err)
	}
	return failures
}
