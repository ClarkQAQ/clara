package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/apipath"
	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/testutil"
)

func prepareTestDownload(t *testing.T, fixture libraryFixture, account string, request string) transferDownloadResponse {
	t.Helper()
	response := fixture.request(t, account, http.MethodPost, "/api/transfers/downloads", []byte(request), http.StatusOK)
	var transfer transferDownloadResponse
	if err := json.Unmarshal(response.Body.Bytes(), &transfer); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(transfer.URL, "/api/library/download/") || transfer.ExpiresAt <= time.Now().UnixMilli() || transfer.Revision == "" {
		t.Fatalf("invalid download preparation: %+v", transfer)
	}
	return transfer
}

func TestTransferDownloadKeepsScopeAndReadMetadata(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.SecretsConfigKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	app := fixture.app
	image, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := fixture.app.Blobs.CreateLibraryNode(t.Context(), "one", "folder", "Private", "root")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Blobs.Write(t.Context(), "one", dir.Path+"/private.gif", image, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	item, err := app.Blobs.Stat(t.Context(), "one", dir.Path+"/private.gif")
	if err != nil {
		t.Fatal(err)
	}
	picture := fmt.Sprintf("{\"target\":{\"kind\":\"library\",\"entryId\":%q,\"name\":\"图片.gif\"},\"purpose\":\"download\"}", item.ID)
	fixture.request(t, "two", http.MethodPost, "/api/transfers/downloads", []byte(picture), http.StatusNotFound)
	fixture.request(t, "one", http.MethodPost, "/api/transfers/downloads", []byte(`{"target":{"kind":"file","path":"/private.gif"},"purpose":"download"}`), http.StatusNotFound)
	transfer := prepareTestDownload(t, fixture, "one", picture)
	if transfer.Size != int64(len(image)) {
		t.Fatalf("download size = %d", transfer.Size)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, transfer.URL, nil)
	request.Header.Set("Range", "bytes=2-4")
	response := httptest.NewRecorder()
	app.Handler(app.Auth.Config).ServeHTTP(response, request)
	if response.Code != http.StatusPartialContent || !bytes.Equal(response.Body.Bytes(), image[2:5]) || !strings.Contains(response.Header().Get("Content-Disposition"), "filename*=") {
		t.Fatalf("range download = %d %q %v", response.Code, response.Body, response.Header())
	}
	if err := app.Blobs.Scope(blob.Memory).Write(t.Context(), "one", blob.MemoryPath, []byte("private note"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	memory := prepareTestDownload(t, fixture, "one", `{"target":{"kind":"memory"},"purpose":"read"}`)
	if memory.DefaultText != "" {
		t.Fatal("memory received default instructions")
	}
	download := prepareTestDownload(t, fixture, "one", `{"target":{"kind":"instructions"},"purpose":"download"}`)
	if download.DefaultText != "" {
		t.Fatal("file download included editor defaults")
	}
	text := fixture.request(t, "", http.MethodGet, memory.URL, nil, http.StatusOK)
	if text.Body.String() != "private note" || text.Header().Get("ETag") != `"`+memory.Revision+`"` || text.Header().Get("Content-Type") != "text/plain; charset=utf-8" || text.Header().Get("Content-Disposition") != "" {
		t.Fatalf("read ticket = %q %v", text.Body, text.Header())
	}
}

func TestTransferDownloadRedirectAndHead(t *testing.T) {
	var mu sync.Mutex
	objects := make(map[string][]byte)
	var getCount int
	var storageRanges []string
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			getCount++
			body, exists := objects[r.URL.Path]
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			if value := r.Header.Get("Range"); value != "" {
				storageRanges = append(storageRanges, value)
				http.ServeContent(w, r, "file", time.Time{}, bytes.NewReader(body))
				return
			}
			_, _ = w.Write(body)
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			objects[r.URL.Path] = body
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(storage.Close)
	cfg := config.Env{
		DataRoot: t.TempDir(), BlobBackend: "s3fs", MaxFileBytes: 1 << 20,
		WebSessionKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		S3Endpoint:    storage.URL, S3Bucket: "fixture", S3Region: "us-east-1", S3AccessKeyID: "test-key",
		S3SecretAccessKey: "test-secret", S3DownloadMode: "redirect", S3Prefix: "private",
		S3CDNURL: "https://cdn.example.invalid/files", S3CDNSigned: true,
	}
	database, err := testutil.Open(t.Context(), cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	fixture := testLibraryWithStore(t, cfg, database)
	if err := fixture.app.Blobs.Write(t.Context(), "one", "/report.txt", []byte("fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	before := getCount
	mu.Unlock()
	transfer := prepareTestDownload(t, fixture, "one", `{"target":{"kind":"file","path":"/report.txt"},"purpose":"download"}`)
	head := fixture.request(t, "", http.MethodHead, transfer.URL, nil, http.StatusOK)
	if head.Header().Get("Content-Length") != "7" || head.Body.Len() != 0 {
		t.Fatalf("HEAD response = %v %q", head.Header(), head.Body)
	}
	redirect := fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusFound)
	destination, err := url.Parse(redirect.Header().Get("Location"))
	if err != nil || destination.Host != "cdn.example.invalid" || destination.Path != "/files/private/"+transfer.Revision {
		t.Fatalf("unexpected CDN redirect %q: %v", destination, err)
	}
	query := destination.Query()
	if query.Get("X-Amz-Signature") == "" || query.Get("response-content-disposition") != "attachment; filename=report.txt" || redirect.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("unexpected signed redirect: query %v, headers %v", query, redirect.Header())
	}
	mu.Lock()
	after := getCount
	mu.Unlock()
	if after != before {
		t.Fatalf("prepare, HEAD and redirect issued %d S3 GET requests", after-before)
	}
	for _, test := range []struct {
		header string
		value  string
		status int
		body   string
	}{
		{header: "Range", value: "bytes=2-4", status: http.StatusPartialContent, body: "xtu"},
		{header: apipath.TransferModeHeader, value: "relay", status: http.StatusOK, body: "fixture"},
		{header: "If-None-Match", value: `"` + transfer.Revision + `"`, status: http.StatusNotModified},
		{header: "If-Match", value: `"another-revision"`, status: http.StatusPreconditionFailed},
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, transfer.URL, nil)
		request.Header.Set(test.header, test.value)
		response := httptest.NewRecorder()
		fixture.app.Handler(cfg).ServeHTTP(response, request)
		if response.Code != test.status || response.Body.String() != test.body || response.Header().Get("Location") != "" {
			t.Fatalf("%s response = %d %q %v", test.header, response.Code, response.Body, response.Header())
		}
	}
	t.Run("preview reads only sampled and requested object bytes", func(t *testing.T) {
		const mediaName = "/movie.mp4"
		mediaBytes := []byte("\x00\x00\x00\x18ftypisom\x00\x00\x00\x00" + strings.Repeat("a", 1024) + "last")
		if err := fixture.app.Blobs.Write(t.Context(), "one", mediaName, mediaBytes, 0600, false, false); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		before := getCount
		mu.Unlock()
		media := prepareTestDownload(t, fixture, "one", `{"target":{"kind":"file","path":"/movie.mp4"},"purpose":"preview"}`)
		if media.ContentType != "video/mp4" || media.Size != int64(len(mediaBytes)) {
			t.Fatalf("preview metadata: %+v", media)
		}
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, media.URL, nil)
		request.Header.Set("Range", "bytes=-4")
		response := httptest.NewRecorder()
		fixture.app.Handler(cfg).ServeHTTP(response, request)
		if response.Code != http.StatusPartialContent || response.Body.String() != "last" || response.Header().Get("Content-Type") != "video/mp4" || response.Header().Get("Location") != "" {
			t.Fatalf("S3 preview response = %d %q %v", response.Code, response.Body, response.Header())
		}
		mu.Lock()
		gets := getCount - before
		ranges := append([]string(nil), storageRanges...)
		mu.Unlock()
		if gets != 2 || len(ranges) != 2 || ranges[0] != "bytes=0-511" || ranges[1] != "bytes=1040-1043" {
			t.Fatalf("S3 preview issued %d GETs, ranges %v", gets, ranges)
		}
	})
	mu.Lock()
	objects["/fixture/private/"+transfer.Revision] = []byte("corrupt")
	mu.Unlock()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, transfer.URL, nil)
	request.Header.Set("Range", "bytes=0-2")
	response := httptest.NewRecorder()
	fixture.app.Handler(cfg).ServeHTTP(response, request)
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "corrupt") {
		t.Fatalf("corrupted range response = %d %q", response.Code, response.Body)
	}
}

type slowDownloadWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
	delay    time.Duration
}

func (w *slowDownloadWriter) SetWriteDeadline(d time.Time) error { w.deadline = d; return nil }

func (w *slowDownloadWriter) Write(p []byte) (int, error) {
	time.Sleep(w.delay)
	if !time.Now().Before(w.deadline) {
		return 0, os.ErrDeadlineExceeded
	}
	return w.ResponseRecorder.Write(p)
}

func TestTransferDownloadWriteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := &slowDownloadWriter{ResponseRecorder: httptest.NewRecorder(), delay: 2 * time.Second}
		w := transferWriter{sink, http.NewResponseController(sink), 3 * time.Second}
		data := make([]byte, 96<<10)
		start := time.Now()
		if n, err := w.Write(data); err != nil || n != len(data) || time.Since(start) <= w.timeout || !sink.deadline.IsZero() {
			t.Fatalf("moving download wrote %d bytes after %v with deadline %v: %v", n, time.Since(start), sink.deadline, err)
		}
		sink.delay = 4 * time.Second
		if n, err := w.Write(data); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) || !sink.deadline.IsZero() {
			t.Fatalf("stalled download wrote %d bytes with deadline %v: %v", n, sink.deadline, err)
		}
	})
}
