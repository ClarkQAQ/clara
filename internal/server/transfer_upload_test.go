package server

import (
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/config"
	"clara-cloud/internal/testutil"
)

func TestTransferUploadRelayPlan(t *testing.T) {
	fixture := testLibrary(t, 0)
	const route = "/api/transfers/uploads"
	const name = "/nested/中文 + 文件.txt"
	request := []byte(fmt.Sprintf(`{"target":{"kind":"file","path":%q},"size":7}`, name))
	fixture.request(t, "", http.MethodPost, route, request, http.StatusUnauthorized)
	response := fixture.request(t, "one", http.MethodPost, route, request, http.StatusOK)
	var plan transferUploadPlan
	if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	endpoint, err := url.Parse(plan.URL)
	if err != nil || endpoint.IsAbs() || endpoint.Path != "/api/files" || endpoint.Query().Get("path") != name ||
		plan.Mode != "relay" || plan.Method != http.MethodPut || plan.UploadID != "" {
		t.Fatalf("unexpected relay plan: %+v (%v)", plan, err)
	}
	fixture.request(t, "one", plan.Method, plan.URL, []byte("fixture"), http.StatusNoContent)
	content, err := fixture.app.Blobs.Read(t.Context(), "one", name)
	if err != nil || string(content) != "fixture" {
		t.Fatalf("saved content = %q, %v", content, err)
	}
	fixture.request(t, "two", http.MethodGet, plan.URL, nil, http.StatusNotFound)
	fixture.request(t, "one", http.MethodPost, route, []byte(`{"target":{"kind":"file","path":"/missing-size"}}`), http.StatusBadRequest)
	fixture.request(t, "one", http.MethodPost, route, []byte(`{"target":{"kind":"file","path":"/oversize"},"size":1048577}`), http.StatusRequestEntityTooLarge)
	fixture.request(t, "one", http.MethodPost, route, []byte(`{"target":{"kind":"index","path":"/file.md"},"size":1,"overwrite":true}`), http.StatusPreconditionRequired)
}

func TestTransferUploadRelaySkillArchive(t *testing.T) {
	fixture := testLibrary(t, 0)
	const route = "/api/transfers/uploads"
	archive := fixtureZip(t, archiveFile{"sample/SKILL.md", "说明", 0}, archiveFile{"sample/empty.txt", "", 0})
	request := []byte(fmt.Sprintf(`{"target":{"kind":"skills_zip","name":"sample.zip"},"size":%d}`, len(archive)))
	response := fixture.request(t, "one", http.MethodPost, route, request, http.StatusOK)
	var plan transferUploadPlan
	if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Mode != "relay" || plan.Method != http.MethodPost || plan.URL != "/api/library/skills?name=sample.zip" {
		t.Fatalf("unexpected archive plan: %+v", plan)
	}
	fixture.request(t, "one", plan.Method, plan.URL, archive, http.StatusNoContent)
	store := fixture.app.Blobs.Scope(blob.Skills)
	content, err := store.Read(t.Context(), "one", "/sample/SKILL.md")
	if err != nil || string(content) != "说明" {
		t.Fatalf("manifest = %q, %v", content, err)
	}
	entry, err := store.Stat(t.Context(), "one", "/sample/empty.txt")
	if err != nil || entry.Size != 0 || entry.Mode.IsDir() {
		t.Fatalf("empty archive member = %+v, %v", entry, err)
	}
}

func TestTransferUploadPresignedCompletion(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	stagedSizes := map[string]int64{}
	copies := 0
	const etag = `"object-etag"`
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		key := request.URL.Path
		switch request.Method {
		case http.MethodPut:
			if encoded := request.Header.Get("X-Amz-Copy-Source"); encoded != "" {
				source, err := url.PathUnescape(encoded)
				if body, found := objects[source]; err == nil && found && request.Header.Get("X-Amz-Copy-Source-If-Match") == etag {
					objects[key] = body
					copies++
					_, _ = io.WriteString(w, `<CopyObjectResult><ETag>"object-etag"</ETag></CopyObjectResult>`)
				} else {
					w.WriteHeader(http.StatusPreconditionFailed)
				}
				return
			}
			if !strings.Contains(key, "/.transfers/upload/") && strings.HasPrefix(request.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
				content, err := io.ReadAll(request.Body)
				if err != nil {
					t.Errorf("read relay body: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				objects[key] = content
				return
			}
			if request.Header.Get("If-None-Match") != "*" {
				t.Errorf("unexpected stage request: %s", key)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if size, ok := stagedSizes[key]; !ok || request.ContentLength != size {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if _, exists := objects[key]; exists {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			content, err := io.ReadAll(request.Body)
			if err != nil {
				t.Errorf("read stage body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			objects[key] = content
			w.Header().Set("ETag", etag)
		case http.MethodGet:
			if content, ok := objects[key]; ok {
				w.Header().Set("ETag", etag)
				_, _ = w.Write(content)
			} else {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
			}
		case http.MethodDelete:
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(storage.Close)
	ctx := t.Context()
	cfg := config.Env{
		DataRoot: t.TempDir(), BlobBackend: "s3fs", MaxFileBytes: 1 << 20, SessionTTL: time.Hour,
		S3Endpoint: storage.URL, S3Bucket: "fixture", S3Region: "us-east-1", S3AccessKeyID: "test-key",
		S3SecretAccessKey: "test-secret", S3UploadMode: "presigned", S3Prefix: "private",
	}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	fixture := testLibraryWithStore(t, cfg, database)
	const route = "/api/transfers/uploads"
	prepare := func(target string, size int) transferUploadPlan {
		t.Helper()
		request := []byte(fmt.Sprintf(`{"target":%s,"size":%d}`, target, size))
		response := fixture.request(t, "one", http.MethodPost, route, request, http.StatusOK)
		var plan transferUploadPlan
		if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil {
			t.Fatal(err)
		}
		address, err := url.Parse(plan.URL)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Mode != "presigned" || plan.Method != http.MethodPut || plan.UploadID == "" || plan.ExpiresAt <= time.Now().UnixMilli() ||
			address.Path != "/fixture/private/.transfers/upload/"+plan.UploadID ||
			address.Query().Get("X-Amz-SignedHeaders") != "content-length;host;if-none-match" ||
			plan.Headers["Content-Length"] != "" || plan.Headers["If-None-Match"] != "*" {
			t.Fatalf("unexpected presigned plan: %+v", plan)
		}
		mu.Lock()
		stagedSizes[address.Path] = int64(size)
		mu.Unlock()
		return plan
	}
	stage := func(plan transferUploadPlan, body string, want int) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, plan.Method, plan.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for name, value := range plan.Headers {
			request.Header.Set(name, value)
		}
		response, err := storage.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("stage upload status = %d, want %d", response.StatusCode, want)
		}
	}
	plan := prepare(`{"kind":"file","path":"/report.txt"}`, len("fixture"))
	stage(plan, "short", http.StatusForbidden)
	stage(plan, "fixture", http.StatusOK)
	if _, err := fixture.app.Blobs.Stat(ctx, "one", "/report.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staged upload was visible before completion: %v", err)
	}
	complete := route + "/" + plan.UploadID + "/complete"
	fixture.request(t, "two", http.MethodPost, complete, nil, http.StatusNotFound)
	first := fixture.request(t, "one", http.MethodPost, complete, nil, http.StatusNoContent)
	stage(plan, "changed", http.StatusPreconditionFailed)
	retry := fixture.request(t, "one", http.MethodPost, complete, []byte(`{}`), http.StatusNoContent)
	wantETag := fmt.Sprintf(`"%x"`, sha512.Sum512([]byte("fixture")))
	if first.Header().Get("ETag") != wantETag || retry.Header().Get("ETag") != wantETag {
		t.Fatalf("upload revision was unstable: %q, %q", first.Header().Get("ETag"), retry.Header().Get("ETag"))
	}
	content, err := fixture.app.Blobs.Read(ctx, "one", "/report.txt")
	if err != nil || string(content) != "fixture" {
		t.Fatalf("saved content = %q, %v", content, err)
	}
	if err := fixture.app.Blobs.CleanTransfers(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "one", http.MethodPost, complete, nil, http.StatusNotFound)
	mu.Lock()
	objectCount, copyCount := len(objects), copies
	canonical := string(objects["/fixture/private/"+strings.Trim(wantETag, `"`)])
	mu.Unlock()
	if copyCount != 1 || objectCount != 1 || canonical != "fixture" {
		t.Fatalf("staging promoted %d times, %d objects after cleanup", copyCount, objectCount)
	}

	skills := fixture.app.Blobs.Scope(blob.Skills)
	if err := skills.Write(ctx, "one", "/writing/SKILL.md", []byte("old rules"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	archive := fixtureZip(t, archiveFile{"SKILL.md", "new rules", 0})
	plan = prepare(`{"kind":"skills_zip","name":"writing.zip"}`, len(archive))
	stage(plan, string(archive), http.StatusOK)
	complete = route + "/" + plan.UploadID + "/complete"
	conflict := fixture.request(t, "one", http.MethodPost, complete, nil, http.StatusConflict)
	var confirmation skillConflicts
	if err := json.Unmarshal(conflict.Body.Bytes(), &confirmation); err != nil || len(confirmation.Conflicts) != 1 || confirmation.Revision == "" {
		t.Fatalf("expected skill overwrite confirmation: %+v, %v", confirmation, err)
	}
	decision := []byte(fmt.Sprintf(`{"revision":%q}`, confirmation.Revision))
	fixture.request(t, "one", http.MethodPost, complete, decision, http.StatusNoContent)
	fixture.request(t, "one", http.MethodPost, complete, decision, http.StatusNoContent)
	content, err = skills.Read(ctx, "one", "/writing/SKILL.md")
	if err != nil || string(content) != "new rules" {
		t.Fatalf("published skill = %q, %v", content, err)
	}
}
