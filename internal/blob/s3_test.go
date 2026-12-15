package blob

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
)

func TestS3CompatibleRoundTrip(t *testing.T) {
	var mu sync.Mutex
	values := map[string][]byte{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/fixture/prefix/") || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
			t.Errorf("unexpected object request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			value, ok := values[r.URL.Path]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprint(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			_, _ = w.Write(value)
		case http.MethodPut:
			value, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if string(value) == "blocked" {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, "<Error><Code>AccessDenied</Code></Error>")
				return
			}
			values[r.URL.Path] = value
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			delete(values, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer backend.Close()
	ctx := context.Background()
	cfg := s3TestConfig(backend.URL)
	cfg.DataRoot = t.TempDir()
	cfg.MaxFileBytes = 1 << 20
	database := openBlobTestDB(t, cfg.DataRoot)
	billingfixture.Enable(t, database, 0)
	if err := testutil.Account(ctx, database, "one", "one@test.local"); err != nil {
		t.Fatal(err)
	}
	store, err := New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/file", []byte("fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	body, err := store.Read(ctx, "one", "/file")
	if err != nil || string(body) != "fixture" {
		t.Fatalf("read %q, %v", body, err)
	}
	_, err = store.ReplaceTree(ctx, "one", "/failed/tree", []TreeFile{
		{Path: "/a", Mode: 0600, Body: []byte("uploaded before failure")},
		{Path: "/b", Mode: 0600, Body: []byte("blocked")},
	}, "")
	if err == nil {
		t.Fatal("failed upload published a tree")
	}
	if _, err := store.Stat(ctx, "one", "/failed"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partially written tree: %v", err)
	}
	if count, err := database.Blob.Query().Count(ctx); err != nil || count != 1 {
		t.Fatalf("failed upload published blob metadata: %d %v", count, err)
	}
	mu.Lock()
	_, orphan := values[fmt.Sprintf("/fixture/prefix/%x", sha512.Sum512([]byte("uploaded before failure")))]
	mu.Unlock()
	if orphan {
		t.Fatal("failed tree retained an unregistered object")
	}
	if err := store.Remove(ctx, "one", "/file", false); err != nil {
		t.Fatal(err)
	}
	if err := store.ClearTrash(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if err := store.CleanUnreferenced(ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(values) != 0 {
		t.Fatal("object remained after GC")
	}
}

func TestS3SignatureV4(t *testing.T) {
	// The GET and PUT examples are from the S3 single-chunk signing reference.
	now := time.Date(2013, time.May, 24, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name          string
		method        string
		path          string
		body          string
		headers       http.Header
		token         string
		signedHeaders string
		signature     string
	}{
		{
			name:          "AWS GET",
			method:        http.MethodGet,
			path:          "/test.txt",
			headers:       http.Header{"Range": {"bytes=0-9"}},
			signedHeaders: "host;range;x-amz-content-sha256;x-amz-date",
			signature:     "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
		},
		{
			name:   "AWS PUT",
			method: http.MethodPut,
			path:   "/test%24file.text",
			body:   "Welcome to Amazon S3.",
			headers: http.Header{
				"Date":                {"Fri, 24 May 2013 00:00:00 GMT"},
				"X-Amz-Storage-Class": {"REDUCED_REDUNDANCY"},
			},
			signedHeaders: "date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class",
			signature:     "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd",
		},
		{
			name:          "DELETE with temporary credentials",
			method:        http.MethodDelete,
			path:          "/base%2Fpath/%E4%B8%AD//..//a%20%2B%25%24/object",
			token:         "fixture+token/=",
			signedHeaders: "host;x-amz-content-sha256;x-amz-date;x-amz-security-token",
			signature:     "62f4a9ac5f5334857337d66ac1755a177652ce24d266aa61d33e13a2ae83b1e5",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), test.method, "https://examplebucket.s3.amazonaws.com"+test.path, strings.NewReader(test.body))
			if err != nil {
				t.Fatal(err)
			}
			for name, values := range test.headers {
				req.Header[name] = values
			}
			credentials := s3Credentials{
				accessKeyID:     "AKIAIOSFODNN7EXAMPLE",
				secretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
				sessionToken:    test.token,
			}
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(test.body)))
			signS3Request(req, hash, credentials, "us-east-1", now)
			want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=" + test.signedHeaders + ",Signature=" + test.signature
			got := strings.ReplaceAll(req.Header.Get("Authorization"), ", ", ",")
			if got != want {
				t.Fatalf("authorization = %q, want %q", got, want)
			}
			if req.Header.Get("X-Amz-Date") != "20130524T000000Z" || req.Header.Get("X-Amz-Content-Sha256") != hash || req.Header.Get("X-Amz-Security-Token") != test.token {
				t.Fatalf("unexpected signing headers: %v", req.Header)
			}
		})
	}
}

func TestS3PresignV4(t *testing.T) {
	const address = "https://examplebucket.s3.amazonaws.com/test.txt"
	const signature = "aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"
	now := time.Date(2013, time.May, 24, 0, 0, 0, 0, time.UTC)
	credentials := s3Credentials{
		accessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		secretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := presignS3Request(req, nil, 24*time.Hour, credentials, "us-east-1", now)
	const want = address + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F20130524%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20130524T000000Z&X-Amz-Expires=86400&X-Amz-SignedHeaders=host&X-Amz-Signature=" + signature
	if err != nil || got != want {
		t.Fatalf("presigned URL = %q, error %v, want %q", got, err, want)
	}
	if _, err := presignS3Request(req, nil, 7*24*time.Hour+time.Second, credentials, "us-east-1", now); err == nil {
		t.Fatal("presigned a URL beyond the S3 maximum lifetime")
	}
	if got := canonicalS3Query(url.Values{"ab": {"1"}, "a": {"\u96ea", "+", " "}, "z": {""}}); got != "a=%20&a=%2B&a=%E9%9B%AA&ab=1&z=" {
		t.Fatalf("canonical query = %q", got)
	}
}

func TestS3TransferEndpoints(t *testing.T) {
	cfg := s3TestConfig("http://s3.internal:9000/backend")
	cfg.S3PublicEndpoint = "https://s3.example.invalid/gateway"
	cfg.S3CDNURL = "https://cdn.example.invalid:443/delivery"
	cfg.S3CDNSigned = true
	cfg.S3CDNSigningHost = "origin.example.invalid"
	cfg.S3SessionToken = "session+token/="
	cfg.S3UploadMode = "presigned"
	cfg.S3DownloadMode = "redirect"
	backend := openS3TestBackend(t, cfg).(objectStore)
	now := time.Date(2026, time.November, 19, 3, 0, 0, 0, time.UTC)
	key := backend.objectKey(".transfers/uploads/file %")
	headers := http.Header{"Content-Length": {"0"}, "If-None-Match": {"*"}}
	put, err := backend.presign(http.MethodPut, key, headers, nil, 5*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	putURL, err := url.Parse(put)
	if err != nil {
		t.Fatal(err)
	}
	if putURL.Host != "s3.example.invalid" || putURL.EscapedPath() != "/gateway/fixture/prefix/.transfers/uploads/file%20%25" ||
		putURL.Query().Get("X-Amz-Security-Token") != cfg.S3SessionToken ||
		putURL.Query().Get("X-Amz-SignedHeaders") != "content-length;host;if-none-match" {
		t.Fatalf("unexpected direct-upload URL %s", putURL)
	}
	query := url.Values{"response-content-disposition": {`attachment; filename="file.txt"`}}
	get, err := backend.presignDownload("prefix/digest", query, 5*time.Minute, now, true)
	if err != nil {
		t.Fatal(err)
	}
	getURL, err := url.Parse(get)
	if err != nil {
		t.Fatal(err)
	}
	if getURL.Host != "cdn.example.invalid:443" || getURL.Path != "/delivery/prefix/digest" ||
		getURL.Query().Get("response-content-disposition") != query.Get("response-content-disposition") {
		t.Fatalf("unexpected CDN URL %s", getURL)
	}
	backend.cdnSigningHost = ""
	getWithoutOverride, err := backend.presignDownload("prefix/digest", query, 5*time.Minute, now, true)
	if err != nil || getWithoutOverride == get {
		t.Fatalf("override did not change the CDN signature: %q, %v", getWithoutOverride, err)
	}
	public, err := backend.cdnURL("public/file ?%")
	if err != nil || public != "https://cdn.example.invalid:443/delivery/public/file%20%3F%25" {
		t.Fatalf("public CDN URL = %q, error %v", public, err)
	}
	if _, err := backend.presignDownload("prefix/../digest", nil, 5*time.Minute, now, false); err == nil {
		t.Fatal("presigned a path the browser would normalize")
	}
	store := &Store{ScopedStore: &ScopedStore{storage: &storage{backend: backend, config: cfg}}}
	if got := strings.Join(store.TransferOrigins(), " "); got != "https://s3.example.invalid https://cdn.example.invalid" {
		t.Fatalf("transfer origins = %q", got)
	}
	store.config.S3UploadMode = "relay"
	if got := strings.Join(store.TransferOrigins(), " "); got != "https://cdn.example.invalid" {
		t.Fatalf("CDN-only transfer origins = %q", got)
	}
}

func TestS3BrowserEndpointRejectsUnsafeHostAndPath(t *testing.T) {
	for _, address := range []string{
		"https://cdn.example.invalid;script-src/", "https://cdn.example.invalid,other.example.invalid/",
		"https://cdn.example.invalid:70000/", "https://[fe80::1%25en0]/", "https://cdn.example.invalid/unsafe/../base",
	} {
		t.Run(address, func(t *testing.T) {
			cfg := s3TestConfig("")
			cfg.S3CDNSigned = true
			cfg.S3CDNURL = address
			if _, err := openBackend(cfg); err == nil || !strings.Contains(err.Error(), "S3_CDN_URL") {
				t.Fatalf("backend error = %v, want S3_CDN_URL configuration error", err)
			}
		})
	}
}

func TestS3UnsignedCDNRejectsPrivateBucket(t *testing.T) {
	for _, bucket := range []string{"", "fixture", "../fixture", "public/../fixture"} {
		cfg := s3TestConfig("")
		cfg.S3CDNURL = "https://cdn.example.invalid/public"
		cfg.S3CDNPublicBucket = bucket
		if _, err := openBackend(cfg); err == nil || !strings.Contains(err.Error(), "S3_CDN_PUBLIC_BUCKET") {
			t.Errorf("backend error for public bucket %q = %v, want S3_CDN_PUBLIC_BUCKET configuration error", bucket, err)
		}
	}
}

func TestS3CopyAcrossBuckets(t *testing.T) {
	for _, test := range []struct {
		name   string
		result string
		code   string
	}{
		{name: "success", result: `<CopyObjectResult><ETag>"result"</ETag></CopyObjectResult>`},
		{name: "embedded error", result: `<Error><Code>SlowDown</Code></Error>`, code: "SlowDown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut || r.URL.Path != "/delivery/public/digest" ||
					r.Header.Get("X-Amz-Copy-Source") != "/fixture/prefix/a%20%2B%25" ||
					r.Header.Get("X-Amz-Copy-Source-If-Match") != `"source"` ||
					r.Header.Get("X-Amz-Metadata-Directive") != "REPLACE" ||
					r.Header.Get("Content-Type") != "application/octet-stream" {
					t.Errorf("unexpected copy request: %s %s %v", r.Method, r.URL.Path, r.Header)
				}
				_, _ = io.WriteString(w, test.result)
			}))
			defer server.Close()
			backend := openS3TestBackend(t, s3TestConfig(server.URL)).(objectStore)
			err := backend.copyAcrossBuckets(t.Context(), "delivery", "public/digest", "prefix/a +%", `"source"`, nil)
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var failure *s3ResponseError
			if !errors.As(err, &failure) || failure.code != test.code {
				t.Fatalf("copy error = %v, want S3 code %q", err, test.code)
			}
		})
	}
}

func TestS3Endpoint(t *testing.T) {
	for _, test := range []struct {
		name    string
		address string
		region  string
		bucket  string
		want    string
	}{
		{name: "regional", region: "us-west-2", bucket: "fixture", want: "https://fixture.s3.us-west-2.amazonaws.com/"},
		{name: "dotted bucket", region: "us-east-1", bucket: "fixture.test", want: "https://s3.us-east-1.amazonaws.com/fixture.test/"},
		{name: "China region", region: "cn-north-1", bucket: "fixture", want: "https://fixture.s3.cn-north-1.amazonaws.com.cn/"},
		{name: "custom host", address: "https://storage.example.invalid/proxy", region: "auto", bucket: "fixture", want: "https://storage.example.invalid/proxy/fixture/"},
		{name: "relative URL", address: "storage.example.invalid"},
		{name: "unsupported scheme", address: "ftp://storage.example.invalid"},
		{name: "with credentials", address: "https://user:password@storage.example.invalid"},
		{name: "with query", address: "https://storage.example.invalid?custom=value"},
		{name: "with fragment", address: "https://storage.example.invalid#fragment"},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, err := s3Endpoint(test.address, test.region, test.bucket)
			if test.want == "" {
				if err == nil || !strings.Contains(err.Error(), "S3_ENDPOINT") || strings.Contains(err.Error(), "password") {
					t.Fatalf("endpoint error = %v, want a configuration error without credentials", err)
				}
				return
			}
			if got := endpoint.String(); err != nil || got != test.want {
				t.Fatalf("endpoint = %q, error %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestS3BackendRequiresExplicitCredentials(t *testing.T) {
	for _, test := range []struct {
		missing string
		clear   func(*config.Env)
	}{
		{missing: "S3_BUCKET", clear: func(cfg *config.Env) { cfg.S3Bucket = "" }},
		{missing: "S3_ACCESS_KEY_ID", clear: func(cfg *config.Env) { cfg.S3AccessKeyID = "" }},
		{missing: "S3_SECRET_ACCESS_KEY", clear: func(cfg *config.Env) { cfg.S3SecretAccessKey = "" }},
	} {
		t.Run(test.missing, func(t *testing.T) {
			cfg := s3TestConfig("")
			test.clear(&cfg)
			if _, err := openBackend(cfg); err == nil || err.Error() != test.missing+" is required" {
				t.Fatalf("backend error = %v, want only the missing variable name", err)
			}
		})
	}
}

func TestS3RequestHost(t *testing.T) {
	for _, test := range []struct {
		address string
		want    string
	}{
		{address: "https://storage.example.invalid:443", want: "storage.example.invalid"},
		{address: "http://storage.example.invalid:80", want: "storage.example.invalid"},
		{address: "http://storage.example.invalid:9000", want: "storage.example.invalid:9000"},
		{address: "http://[::1]:80", want: "[::1]"},
		{address: "http://[::1]:9000", want: "[::1]:9000"},
	} {
		t.Run(test.address, func(t *testing.T) {
			endpoint, err := url.Parse(test.address)
			if err != nil {
				t.Fatal(err)
			}
			if got := s3RequestHost(*endpoint); got != test.want {
				t.Errorf("request host = %q, want %q", got, test.want)
			}
		})
	}
}

func TestS3BackendObjectPathAndBytes(t *testing.T) {
	var payload bytes.Buffer
	zipper := gzip.NewWriter(&payload)
	if _, err := zipper.Write([]byte("fixture contents")); err != nil {
		t.Fatal(err)
	}
	if err := zipper.Close(); err != nil {
		t.Fatal(err)
	}
	checksumHeader, checksumValue := "Content-Md5", "1B2M2Y8AsgTpgAmY7PhCfg=="
	if _, err := md5.New().Write(nil); err != nil {
		checksumHeader, checksumValue = "X-Amz-Checksum-Sha256", "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		const path = "/base/path/fixture/%E4%B8%AD%E6%96%87//..//a%20%2B%25%24/%252F/object"
		if req.RequestURI != path {
			t.Errorf("request URI = %q, want %q", req.RequestURI, path)
		}
		if req.Header.Get("X-Amz-Security-Token") != "session-token" || !strings.Contains(req.Header.Get("Authorization"), "x-amz-security-token") {
			t.Errorf("session token was not sent and signed")
		}
		switch req.Method {
		case http.MethodGet:
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(payload.Bytes())
		case http.MethodPut:
			body, err := io.ReadAll(req.Body)
			if err != nil || len(body) != 0 || req.ContentLength != 0 || len(req.TransferEncoding) != 0 {
				t.Errorf("invalid empty upload: body %q, content length %d, transfer encoding %v, error %v", body, req.ContentLength, req.TransferEncoding, err)
			}
			if got := req.Header.Get(checksumHeader); got != checksumValue {
				t.Errorf("empty upload checksum %s = %q, want %q", checksumHeader, got, checksumValue)
			}
			if checksumHeader == "X-Amz-Checksum-Sha256" && req.Header.Get("X-Amz-Sdk-Checksum-Algorithm") != "SHA256" {
				t.Error("empty upload did not specify the SHA-256 checksum algorithm")
			}
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected method %s", req.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	cfg := s3TestConfig(server.URL + "/base%2Fpath/")
	cfg.S3Prefix = "//\u4e2d\u6587//..//a +%$/%2F/"
	cfg.S3SessionToken = "session-token"
	store := openS3TestBackend(t, cfg)
	ctx := t.Context()
	if err := store.put(ctx, "object", nil); err != nil {
		t.Fatal(err)
	}
	const limit = 5
	got, err := store.read(ctx, "object", limit)
	if err != nil || !bytes.Equal(got, payload.Bytes()[:limit]) {
		t.Fatalf("limited raw body = %x, error %v", got, err)
	}
	if err := store.remove(ctx, "object"); err != nil {
		t.Fatal(err)
	}
}

func TestS3BackendReadErrors(t *testing.T) {
	for _, test := range []struct {
		name    string
		status  int
		body    string
		missing bool
		detail  string
	}{
		{name: "NoSuchKey", status: http.StatusNotFound, body: "<Error><Code>NoSuchKey</Code></Error>", missing: true},
		{name: "NotFound", status: http.StatusNotFound, body: "<Error><Code>NotFound</Code></Error>", missing: true},
		{name: "empty not found", status: http.StatusNotFound, missing: true},
		{name: "NoSuchBucket", status: http.StatusNotFound, body: "<Error><Code>NoSuchBucket</Code></Error>", detail: "NoSuchBucket"},
		{name: "AccessDenied", status: http.StatusForbidden, body: "<Error><Code>AccessDenied</Code></Error>", detail: "AccessDenied"},
		{name: "proxy not found", status: http.StatusNotFound, body: "<html>route missing</html>", detail: "404"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			store := openS3TestBackend(t, s3TestConfig(server.URL))
			_, err := store.read(t.Context(), "object", 10)
			if err == nil || errors.Is(err, fs.ErrNotExist) != test.missing {
				t.Fatalf("read error = %v, want missing = %t", err, test.missing)
			}
			if !strings.Contains(err.Error(), test.detail) {
				t.Errorf("read error %q does not include %q", err, test.detail)
			}
		})
	}
}

func TestS3BackendRetryReplaysUpload(t *testing.T) {
	for _, test := range []struct {
		name     string
		failures int32
	}{
		{name: "success on third attempt", failures: 2},
		{name: "stop after third failure", failures: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				body, err := io.ReadAll(req.Body)
				if err != nil || string(body) != "fixture" || req.ContentLength != int64(len(body)) {
					t.Errorf("invalid upload attempt: body %q, content length %d, error %v", body, req.ContentLength, err)
				}
				if req.Header.Get("X-Amz-Content-Sha256") != fmt.Sprintf("%x", sha256.Sum256(body)) {
					t.Errorf("attempt has the wrong payload hash")
				}
				if attempts.Add(1) <= test.failures {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, "<Error><Code>SlowDown</Code></Error>")
				}
			}))
			defer server.Close()
			store := openS3TestBackend(t, s3TestConfig(server.URL))
			err := store.put(t.Context(), "object", []byte("fixture"))
			if wantError := test.failures == 3; (err != nil) != wantError {
				t.Fatalf("put error = %v, want error = %t", err, wantError)
			}
			if got := attempts.Load(); got != 3 {
				t.Errorf("attempts = %d, want 3", got)
			}
		})
	}
}

func TestS3BackendRetryRespectsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		cancel()
	}))
	defer server.Close()
	store := openS3TestBackend(t, s3TestConfig(server.URL))
	if _, err := store.read(ctx, "object", 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("read error = %v, want %v", err, context.Canceled)
	}
	if got := attempts.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

func TestS3BackendDoesNotRedirect(t *testing.T) {
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("S3 request followed redirect")
		w.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	cfg := s3TestConfig(server.URL)
	cfg.S3SessionToken = "session-token"
	store := openS3TestBackend(t, cfg)
	if _, err := store.read(t.Context(), "object", 10); err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("read error = %v, want HTTP 307", err)
	}
}

func s3TestConfig(endpoint string) config.Env {
	return config.Env{
		BlobBackend:       "s3fs",
		S3Endpoint:        endpoint,
		S3Bucket:          "fixture",
		S3Region:          "us-east-1",
		S3Prefix:          "prefix",
		S3AccessKeyID:     "fixture-key",
		S3SecretAccessKey: "fixture-secret",
	}
}

func openS3TestBackend(t *testing.T, cfg config.Env) backend {
	t.Helper()
	store, err := openBackend(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return store
}
