package blob

import (
	"bytes"
	"context"
	"crypto/sha512"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
)

func TestS3DirectUploadPublishesAndCleansUp(t *testing.T) {
	fixture := newS3TransferFixture(t)
	cfg := s3TestConfig(fixture.server.URL)
	cfg.S3UploadMode = "presigned"
	store := openS3TransferStore(t, cfg)
	ctx := t.Context()
	const target = "/direct.txt"
	body := []byte("direct upload contents")
	// Unconfirmed uploads (including failed transfers awaiting retry) must not
	// exhaust an account's ability to submit the remaining files.
	for i := range 8 {
		if _, err := store.BeginUpload(ctx, "one", fmt.Sprintf("/pending-%d", i), 1); err != nil {
			t.Fatal(err)
		}
	}
	grant, err := store.BeginUpload(ctx, "one", target, int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	if grant.Headers.Get("If-None-Match") != "*" || grant.Headers.Get("Content-Length") != "" {
		t.Fatalf("unexpected browser request headers %v", grant.Headers)
	}
	put, err := http.NewRequestWithContext(ctx, http.MethodPut, grant.URL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	put.Header = grant.Headers
	response, err := fixture.server.Client().Do(put)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("direct PUT status = %d", response.StatusCode)
	}
	if _, _, err := store.OpenUpload(ctx, "two", grant.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("another account accessed the upload: %v", err)
	}
	if _, err := store.Read(ctx, "one", target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary object was already visible: %v", err)
	}
	session, source, err := store.OpenUpload(ctx, "one", grant.ID)
	if err != nil || session.Target != target || session.Size != int64(len(body)) || source == nil {
		t.Fatalf("upload session = %+v, reader = %v, error = %v", session, source, err)
	}
	defer source.Close()
	revision, err := store.CompleteUpload(ctx, session, func(ctx context.Context) (string, error) {
		return store.WriteStream(ctx, "one", target, source, 0600, true, false, "")
	})
	if err != nil || revision != fmt.Sprintf("%x", sha512.Sum512(body)) {
		t.Fatalf("upload completion revision = %q, error = %v", revision, err)
	}
	read, err := store.Read(ctx, "one", target)
	if err != nil || !bytes.Equal(read, body) {
		t.Fatalf("published contents = %q, error = %v", read, err)
	}
	completed, reader, err := store.OpenUpload(ctx, "one", grant.ID)
	if err != nil || !completed.Completed || completed.Revision != revision || reader != nil {
		t.Fatalf("resumed upload = %+v, reader = %v, error = %v", completed, reader, err)
	}
	stagingPath := "/fixture/prefix/.transfers/upload/" + grant.ID
	if _, ok := fixture.get(stagingPath); !ok {
		t.Fatal("staging object was deleted before the signed PUT expired")
	}
	if err := store.CleanTransfers(ctx, time.UnixMilli(store.db.BlobTransfer.GetX(ctx, grant.ID).CleanupAt)); err != nil {
		t.Fatal(err)
	}
	if _, ok := fixture.get(stagingPath); ok {
		t.Fatal("expired staging object remains")
	}
	if final, ok := fixture.get("/fixture/prefix/" + revision); !ok || !bytes.Equal(final.body, body) {
		t.Fatal("staging cleanup deleted the published object")
	}
}

func TestS3UnsignedCDNPublishesOnlyToDeliveryBucket(t *testing.T) {
	fixture := newS3TransferFixture(t)
	cfg := s3TestConfig(fixture.server.URL)
	cfg.S3DownloadMode = "redirect"
	cfg.S3CDNURL = fixture.server.URL + "/delivery"
	cfg.S3CDNPublicBucket = "delivery"
	store := openS3TransferStore(t, cfg)
	ctx := t.Context()
	body := []byte("download contents")
	if err := store.Write(ctx, "one", "/download.txt", body, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	content, err := store.DownloadMetadata(ctx, "one", "/download.txt")
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Minute)
	const contentType = "application/octet-stream"
	const disposition = `attachment; filename="download.txt"`
	publicLink, err := store.DownloadRedirect(ctx, content, contentType, disposition, expires, true)
	if err != nil {
		t.Fatal(err)
	}
	public, err := url.Parse(publicLink)
	if err != nil || !strings.HasPrefix(public.Path, "/delivery/downloads/") || public.RawQuery != "" {
		t.Fatalf("public download URL = %q, error = %v", publicLink, err)
	}
	object, ok := fixture.get(public.Path)
	if !ok || !bytes.Equal(object.body, body) || object.header.Get("Content-Disposition") != disposition {
		t.Fatalf("public object = %+v", object)
	}
	privateLink, err := store.DownloadRedirect(ctx, content, contentType, disposition, expires, false)
	if err != nil {
		t.Fatal(err)
	}
	private, err := url.Parse(privateLink)
	if err != nil || private.Path != "/fixture/prefix/"+content.Revision || private.Query().Get("X-Amz-Signature") == "" {
		t.Fatalf("private download URL = %q, error = %v", privateLink, err)
	}
	if err := store.CleanTransfers(ctx, expires.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok := fixture.get(public.Path); ok {
		t.Fatal("expired public copy remains")
	}
	if _, ok := fixture.get(private.Path); !ok {
		t.Fatal("public cleanup deleted the private original")
	}
}

func openS3TransferStore(t *testing.T, cfg config.Env) *Store {
	t.Helper()
	cfg.DataRoot = t.TempDir()
	cfg.MaxFileBytes = 1 << 20
	database := openBlobTestDB(t, cfg.DataRoot)
	billingfixture.Enable(t, database, 0)
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(t.Context(), database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	store, err := New(t.Context(), database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

type s3TransferObject struct {
	body   []byte
	header http.Header
}

type s3TransferFixture struct {
	server  *httptest.Server
	mu      sync.Mutex
	objects map[string]s3TransferObject
}

func newS3TransferFixture(t *testing.T) *s3TransferFixture {
	t.Helper()
	fixture := &s3TransferFixture{objects: make(map[string]s3TransferObject)}
	fixture.server = httptest.NewServer(http.HandlerFunc(fixture.serve))
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (f *s3TransferFixture) get(path string) (s3TransferObject, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	object, ok := f.objects[path]
	return object, ok
}

func (f *s3TransferFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.URL.Path
	object, exists := f.objects[key]
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
			}
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(object.body)))
		w.Header().Set("ETag", `"fixture-etag"`)
		if r.Method == http.MethodGet {
			_, _ = w.Write(object.body)
		}
	case http.MethodPut:
		if copySource := r.Header.Get("X-Amz-Copy-Source"); copySource != "" {
			sourceKey, err := url.PathUnescape(copySource)
			source, found := f.objects[sourceKey]
			if err != nil || !found || r.Header.Get("X-Amz-Copy-Source-If-Match") != `"fixture-etag"` {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			f.objects[key] = s3TransferObject{body: source.body, header: r.Header.Clone()}
			_, _ = io.WriteString(w, `<CopyObjectResult><ETag>"fixture-etag"</ETag></CopyObjectResult>`)
			return
		}
		if r.Header.Get("If-None-Match") == "*" && exists {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		if strings.Contains(key, "/.transfers/upload/") &&
			(r.URL.Query().Get("X-Amz-Signature") == "" || r.Header.Get("If-None-Match") != "*") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || r.ContentLength != int64(len(body)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.objects[key] = s3TransferObject{body: body, header: r.Header.Clone()}
	case http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestS3DirectUploadImageBlurHash(t *testing.T) {
	fixture := newS3TransferFixture(t)
	cfg := s3TestConfig(fixture.server.URL)
	cfg.S3UploadMode = "presigned"
	s := openS3TransferStore(t, cfg)
	t.Cleanup(s.Close)
	ctx := t.Context()
	var body bytes.Buffer
	if err := png.Encode(&body, image.NewRGBA(image.Rect(0, 0, 48, 24))); err != nil {
		t.Fatal(err)
	}
	grant, err := s.BeginUpload(ctx, "one", "/picture.png", int64(body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, grant.URL, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = grant.Headers
	response, err := fixture.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatal(response.Status)
	}
	session, reader, err := s.OpenUpload(ctx, "one", grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := s.CompleteUpload(ctx, session, func(ctx context.Context) (string, error) {
		return s.WriteStream(ctx, "one", session.Target, reader, 0600, false, false, "")
	}); err != nil {
		t.Fatal(err)
	}
	info, err := s.DownloadMetadata(ctx, "one", session.Target)
	if err != nil || info.BlurHash == "" || info.ImageWidth != 48 || info.ImageHeight != 24 {
		t.Fatalf("S3 preview: %+v, %v", info.ImagePreview, err)
	}
}
