package server

import (
	"crypto/sha512"
	"encoding/base64"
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

	"clara/internal/agentfs"
	"clara/internal/apipath"
	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/blob"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/runtimesettings"
	"clara/internal/testutil"
)

func TestTransferUploadRelayPlan(t *testing.T) {
	fixture := testLibrary(t, 0)
	const route = "/api/transfers/uploads"
	const name = "/nested/\u4e2d\u6587 + \u6587\u4ef6.txt"
	request := []byte(fmt.Sprintf(`{"target":{"kind":"file","path":%q},"size":7}`, name))
	fixture.request(t, "", http.MethodPost, route, request, http.StatusUnauthorized)
	escaped := `{"target":{"kind":"file","path":"/` + strings.Repeat(strings.Repeat(`\u0061`, 150)+"/", 20) + "end" + `"},"size":7}`
	fixture.request(t, "one", http.MethodPost, route, []byte(escaped), http.StatusOK)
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
	missingRevision := fixture.request(t, "one", http.MethodPost, route, []byte(`{"target":{"kind":"index","path":"/file.md"},"size":1,"overwrite":true}`), http.StatusPreconditionRequired)
	if reason := missingRevision.Header().Get(apperror.HTTPCodeHeader); reason != "document_revision_required" {
		t.Fatalf("unexpected missing revision reason %q", reason)
	}
}

func TestTransferUploadRelayChineseMP3LibraryCategory(t *testing.T) {
	body := []byte("\xff\xfb\x90\x00" + strings.Repeat("a", 420))
	fixture := testLibrary(t, int64(len(body)))
	const filename = "在梦里-在虚无中永存.mp3"
	prepare := func(name string) string {
		t.Helper()
		intent := fmt.Sprintf(`{"target":{"kind":"file","path":%q},"size":%d}`, "/"+name, len(body))
		resp := fixture.request(t, "one", http.MethodPost, "/api/transfers/uploads", []byte(intent), http.StatusOK)
		var plan transferUploadPlan
		if err := json.Unmarshal(resp.Body.Bytes(), &plan); err != nil {
			t.Fatal(err)
		}
		return plan.URL
	}
	endpoint := prepare(filename)
	fixture.request(t, "one", http.MethodPut, endpoint, body, http.StatusNoContent)
	listed := fixture.request(t, "one", http.MethodGet, "/api/library/entries?category=media", nil, http.StatusOK)
	var items blob.LibraryPage
	if err := json.Unmarshal(listed.Body.Bytes(), &items); err != nil || len(items.Entries) != 1 ||
		items.Entries[0].Name != filename || items.Entries[0].Kind != "audio" {
		t.Fatalf("media category = %+v, %v", items, err)
	}
	preview := fixture.request(t, "one", http.MethodGet, "/api/library/content?id="+items.Entries[0].ID, nil, http.StatusOK)
	if actual := preview.Header().Get("Content-Type"); actual != "audio/mpeg" || preview.Body.String() != string(body) {
		t.Fatalf("MP3 preview: got type %q and %d bytes", actual, preview.Body.Len())
	}
	duplicate := fixture.request(t, "one", http.MethodPut, endpoint, body, http.StatusConflict)
	if reason := duplicate.Header().Get(apperror.HTTPCodeHeader); reason != "resource_exists" {
		t.Fatalf("duplicate reason = %q", reason)
	}
	full := fixture.request(t, "one", http.MethodPut, prepare("第二个.mp3"), body, http.StatusInsufficientStorage)
	if reason := full.Header().Get(apperror.HTTPCodeHeader); reason != "storage_quota_exceeded" {
		t.Fatalf("storage quota reason = %q", reason)
	}
}

func TestTransferUploadRelayVirtualText(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	read := func(account, kind, want string) string {
		t.Helper()
		intent := fmt.Sprintf(`{"target":{"kind":%q},"purpose":"read"}`, kind)
		download := prepareTestDownload(t, fixture, account, intent)
		response := fixture.request(t, "", http.MethodGet, download.URL, nil, http.StatusOK)
		if response.Body.String() != want || response.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatalf("%s returned %q (%v), want %q", kind, response.Body, response.Header(), want)
		}
		return fmt.Sprintf(`"%s"`, download.Revision)
	}
	save := func(kind, route, revision, body string, want int) string {
		t.Helper()
		intent := fmt.Sprintf(`{"target":{"kind":%q},"size":%d,"revision":%q}`, kind, len(body), revision)
		prepared := fixture.request(t, "one", http.MethodPost, "/api/transfers/uploads", []byte(intent), http.StatusOK)
		var plan transferUploadPlan
		if err := json.Unmarshal(prepared.Body.Bytes(), &plan); err != nil {
			t.Fatal(err)
		}
		if plan.Mode != "relay" || plan.Method != http.MethodPut || plan.URL != route || plan.Headers["If-Match"] != revision {
			t.Fatalf("unexpected %s upload plan: %+v", kind, plan)
		}
		request := httptest.NewRequest(plan.Method, plan.URL, strings.NewReader(body)).WithContext(t.Context())
		request.Header.Set("Authorization", "Bearer "+fixture.token["one"])
		request.Header.Set("If-Match", plan.Headers["If-Match"])
		response := httptest.NewRecorder()
		fixture.app.Handler(fixture.app.Auth.Config).ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("saving %s returned %d (%q), want %d", kind, response.Code, response.Body, want)
		}
		return response.Header().Get("ETag")
	}

	const conversationRoute = "/api/library/instructions"
	const residentRoute = "/api/library/resident-instructions"
	fixture.request(t, "", http.MethodGet, residentRoute, nil, http.StatusUnauthorized)
	conversationEmpty := read("one", "instructions", "")
	residentEmpty := read("one", "resident_instructions", "")
	save("instructions", conversationRoute, conversationEmpty, "\u5bf9\u8bdd\u89c4\u5219", http.StatusNoContent)
	residentRevision := save("resident_instructions", residentRoute, residentEmpty, "Clara \u89c4\u5219", http.StatusNoContent)
	save("instructions", conversationRoute, conversationEmpty, "\u8fc7\u671f\u8349\u7a3f", http.StatusPreconditionFailed)
	save("resident_instructions", residentRoute, residentEmpty, "\u8fc7\u671f\u8349\u7a3f", http.StatusPreconditionFailed)
	if current := read("one", "resident_instructions", "Clara \u89c4\u5219"); current != residentRevision {
		t.Fatalf("resident read revision = %s, want %s", current, residentRevision)
	}
	read("two", "resident_instructions", "")
	read("two", "instructions", "")
	save("resident_instructions", residentRoute, residentRevision, "", http.StatusNoContent)
	read("one", "resident_instructions", "")
	read("one", "instructions", "\u5bf9\u8bdd\u89c4\u5219")

	const memoryRoute = "/api/library/memory"
	const memoryText = "Private memory"
	memoryEmpty := read("one", "memory", "")
	memoryRevision := save("memory", memoryRoute, memoryEmpty, memoryText, http.StatusNoContent)
	if current := read("one", "memory", memoryText); current != memoryRevision {
		t.Fatalf("memory read revision = %s, want %s", current, memoryRevision)
	}
	read("two", "memory", "")
	memory, err := fixture.app.Blobs.Scope(blob.Memory).Stat(t.Context(), "one", blob.MemoryPath)
	if err != nil || memory.ID == "" {
		t.Fatalf("saved memory: %+v, %v", memory, err)
	}
	fixture.request(t, "one", http.MethodGet, "/api/library/entry?id="+memory.ID, nil, http.StatusNotFound)
	fixture.request(t, "one", http.MethodGet, "/api/library/content?id="+memory.ID, nil, http.StatusNotFound)
	fixture.request(t, "one", http.MethodGet, "/api/files?path=/MEMORY.md", nil, http.StatusNotFound)
}

func TestTransferUploadRelaySkillPackArchive(t *testing.T) {
	fixture := testLibrary(t, 0)
	const route = "/api/transfers/uploads"
	pack := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Writing")
	archive := fixtureZip(t, archiveFile{"sample/SKILL.md", "\u8bf4\u660e", 0}, archiveFile{"sample/empty.txt", "", 0})
	request := []byte(fmt.Sprintf(`{"target":{"kind":"pack_zip","entryId":%q,"name":"sample.zip"},"size":%d}`, pack.EntryID, len(archive)))
	response := fixture.request(t, "one", http.MethodPost, route, request, http.StatusOK)
	var plan transferUploadPlan
	if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Mode != "relay" || plan.Method != http.MethodPost || plan.URL != "/api/library/packs/"+pack.EntryID+"/zip?name=sample.zip" {
		t.Fatalf("unexpected archive plan: %+v", plan)
	}
	fixture.request(t, "one", plan.Method, plan.URL, archive, http.StatusNoContent)
	store := fixture.app.Blobs
	content, _, err := store.PackReadVersion(t.Context(), "one", pack.EntryID, "/sample/SKILL.md")
	if err != nil || string(content) != "\u8bf4\u660e" {
		t.Fatalf("manifest = %q, %v", content, err)
	}
	entry, err := store.PackStat(t.Context(), "one", pack.EntryID, "/sample/empty.txt")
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
		DataRoot: t.TempDir(), BlobBackend: "s3fs", MaxFileBytes: 1 << 20,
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
	t.Run("same-origin relay", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, route,
			strings.NewReader(`{"target":{"kind":"file","path":"/relay.txt"},"size":7}`)).WithContext(t.Context())
		request.Header.Set("Authorization", "Bearer "+fixture.token["one"])
		request.Header.Set(apipath.TransferModeHeader, "relay")
		response := httptest.NewRecorder()
		fixture.app.Handler(cfg).ServeHTTP(response, request)
		var plan transferUploadPlan
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &plan) != nil || plan.Mode != "relay" {
			t.Fatalf("Desktop upload = %d %s", response.Code, response.Body.String())
		}
	})
	prepareAs := func(t *testing.T, actor, target string, size int, revision string) transferUploadPlan {
		t.Helper()
		request := []byte(fmt.Sprintf(`{"target":%s,"size":%d,"overwrite":%t,"revision":%q}`, target, size, revision != "", revision))
		response := fixture.request(t, actor, http.MethodPost, route, request, http.StatusOK)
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
	prepare := func(t *testing.T, target string, size int, revision string) transferUploadPlan {
		t.Helper()
		return prepareAs(t, "one", target, size, revision)
	}
	stage := func(t *testing.T, plan transferUploadPlan, body string, want int) {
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
	plan := prepare(t, `{"kind":"file","path":"/report.txt"}`, len("fixture"), "")
	stage(t, plan, "short", http.StatusForbidden)
	stage(t, plan, "fixture", http.StatusOK)
	if _, err := fixture.app.Blobs.Stat(ctx, "one", "/report.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staged upload was visible before completion: %v", err)
	}
	complete := route + "/" + plan.UploadID + "/complete"
	fixture.request(t, "two", http.MethodPost, complete, nil, http.StatusNotFound)
	first := fixture.request(t, "one", http.MethodPost, complete, nil, http.StatusNoContent)
	stage(t, plan, "changed", http.StatusPreconditionFailed)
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
	t.Run("retired standalone completion", func(t *testing.T) {
		const body = "old upload"
		for _, target := range []string{`{"kind":"sticker","path":"/old.gif"}`, `{"kind":"skills_zip","name":"old.zip"}`} {
			grant, err := fixture.app.Blobs.BeginUpload(ctx, "one", `{"target":`+target+`}`, int64(len(body)))
			if err != nil {
				t.Fatal(err)
			}
			address, err := url.Parse(grant.URL)
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			stagedSizes[address.Path] = int64(len(body))
			mu.Unlock()
			stage(t, transferUploadPlan{Method: http.MethodPut, URL: grant.URL, Headers: map[string]string{"If-None-Match": "*"}}, body, http.StatusOK)
			fixture.request(t, "one", http.MethodPost, route+"/"+grant.ID+"/complete", nil, http.StatusBadRequest)
			if err := database.BlobTransfer.UpdateOneID(grant.ID).SetCompleted(true).SetRevision("old-revision").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			fixture.request(t, "one", http.MethodPost, route+"/"+grant.ID+"/complete", nil, http.StatusNotFound)
		}
		if err := fixture.app.Blobs.CleanTransfers(ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(objects) != 1 || copies != 1 {
			t.Fatalf("retired transfers left %d objects and %d copies", len(objects), copies)
		}
	})
	t.Run("shared pack completion", func(t *testing.T) {
		pack := createLibraryPack(t, fixture, "one", blob.StickerPacks, "Team stickers")
		invite := createTestShareLink(t, fixture.app, fixture, &v1.ShareTarget{EntryId: pack.EntryID}, blob.ShareEditor)
		acceptTestShareLink(t, fixture.app, fixture, invite, "two")
		image, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
		if err != nil {
			t.Fatal(err)
		}
		target := func(path string) string {
			return fmt.Sprintf(`{"kind":"pack_sticker","entryId":%q,"path":%q}`, pack.EntryID, path)
		}
		allowed := prepareAs(t, "two", target("/added.gif"), len(image), "")
		stage(t, allowed, string(image), http.StatusOK)
		complete := route + "/" + allowed.UploadID + "/complete"
		first := fixture.request(t, "two", http.MethodPost, complete, nil, http.StatusNoContent)
		retry := fixture.request(t, "two", http.MethodPost, complete, nil, http.StatusNoContent)
		if first.Header().Get("ETag") == "" || retry.Header().Get("ETag") != first.Header().Get("ETag") {
			t.Fatalf("shared upload retry changed the revision: %v, %v", first.Header(), retry.Header())
		}
		if body, _, err := fixture.app.Blobs.PackReadVersion(ctx, "one", pack.EntryID, "/added.gif"); err != nil || string(body) != string(image) {
			t.Fatalf("shared upload stored %q, %v", body, err)
		}
		denied := prepareAs(t, "two", target("/denied.gif"), len(image), "")
		stage(t, denied, string(image), http.StatusOK)
		if _, err := fixture.app.Blobs.UpdateMember(ctx, "one", pack.EntryID, "two", blob.ShareViewer); err != nil {
			t.Fatal(err)
		}
		fixture.request(t, "two", http.MethodPost, route+"/"+denied.UploadID+"/complete", nil, http.StatusForbidden)
		if _, err := fixture.app.Blobs.PackStat(ctx, "one", pack.EntryID, "/denied.gif"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("upload survived downgrade: %v", err)
		}
	})
	t.Run("conditional workspace replacement", func(t *testing.T) {
		const target = `{"kind":"file","path":"/report.txt"}`
		const updated = "edited report"
		const stale = "stale draft"
		editing := prepare(t, target, len(updated), wantETag)
		competing := prepare(t, target, len(stale), wantETag)
		stage(t, editing, updated, http.StatusOK)
		stage(t, competing, stale, http.StatusOK)
		newETag := fixture.request(t, "one", http.MethodPost, route+"/"+editing.UploadID+"/complete", nil, http.StatusNoContent).Header().Get("ETag")
		conflict := fixture.request(t, "one", http.MethodPost, route+"/"+competing.UploadID+"/complete", nil, http.StatusPreconditionFailed)
		if reason := conflict.Header().Get(apperror.HTTPCodeHeader); reason != "document_conflict" {
			t.Fatalf("unexpected upload conflict reason %q", reason)
		}
		if got := fixture.request(t, "one", http.MethodGet, "/api/files?path=/report.txt", nil, http.StatusOK); got.Header().Get("ETag") != newETag || newETag == wantETag || got.Body.String() != updated {
			t.Fatalf("conditional upload persisted %q with headers %v, expected %q with %q", got.Body.String(), got.Header(), updated, newETag)
		}
	})

	t.Run("conversation upload", func(t *testing.T) {
		const name = "/mnt/files/4115adc6-4d3f-489a-a3fd-38de653774a0/report.txt"
		const body = "report attachment"
		plan := prepare(t, `{"kind":"conversation_upload","path":"`+name+`"}`, len(body), "")
		stage(t, plan, body, http.StatusOK)
		complete := route + "/" + plan.UploadID + "/complete"
		first := fixture.request(t, "one", http.MethodPost, complete, nil, http.StatusOK)
		retry := fixture.request(t, "one", http.MethodPost, complete, nil, http.StatusOK)
		if first.Header().Get("ETag") != retry.Header().Get("ETag") || first.Header().Get("ETag") == "" {
			t.Fatalf("conversation upload revision changed: %v, %v", first.Header(), retry.Header())
		}
		var node blob.ChatFile
		if err := json.Unmarshal(first.Body.Bytes(), &node); err != nil || node.ID == "" || first.Body.String() != retry.Body.String() {
			t.Fatalf("unstable node: %v, %v", node, err)
		}
		object, err := fixture.app.Blobs.ChatFileContent(ctx, "one", node.Path)
		if err != nil {
			t.Fatal(err)
		}
		content, err := fixture.app.Blobs.ReadDownload(ctx, object)
		if err != nil || string(content) != body {
			t.Fatalf("conversation upload content = %q, %v", content, err)
		}
		if files, _, err := fixture.app.Blobs.ListConversationFiles(ctx, "one", "", "", 10); err != nil || len(files) != 0 {
			t.Fatalf("staged upload appeared in conversation files: %+v, %v", files, err)
		}
	})

	pack := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Writing")
	skills := fixture.app.Blobs.Scope(blob.SkillPacks)
	if err := skills.Write(ctx, "one", "/Writing/writing/SKILL.md", []byte("old rules"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	archive := fixtureZip(t, archiveFile{"SKILL.md", "new rules", 0})
	plan = prepare(t, fmt.Sprintf(`{"kind":"pack_zip","entryId":%q,"name":"writing.zip"}`, pack.EntryID), len(archive), "")
	stage(t, plan, string(archive), http.StatusOK)
	complete = route + "/" + plan.UploadID + "/complete"
	conflict := fixture.request(t, "one", http.MethodPost, complete, nil, http.StatusConflict)
	var confirmation skillConflicts
	if err := json.Unmarshal(conflict.Body.Bytes(), &confirmation); err != nil || len(confirmation.Conflicts) != 1 || confirmation.Revision == "" {
		t.Fatalf("expected skill overwrite confirmation: %+v, %v", confirmation, err)
	}
	decision := []byte(fmt.Sprintf(`{"revision":%q}`, confirmation.Revision))
	fixture.request(t, "one", http.MethodPost, complete, decision, http.StatusNoContent)
	fixture.request(t, "one", http.MethodPost, complete, decision, http.StatusNoContent)
	content, err = skills.Read(ctx, "one", "/Writing/writing/SKILL.md")
	if err != nil || string(content) != "new rules" {
		t.Fatalf("published skill = %q, %v", content, err)
	}

	t.Run("resident instructions", func(t *testing.T) {
		const endpoint = "/api/library/resident-instructions"
		const target = `{"kind":"resident_instructions"}`
		initial := fixture.request(t, "one", http.MethodHead, endpoint, nil, http.StatusOK).Header().Get("ETag")
		save := func(body, revision string, want int) string {
			t.Helper()
			plan := prepare(t, target, len(body), revision)
			stage(t, plan, body, http.StatusOK)
			response := fixture.request(t, "one", http.MethodPost, route+"/"+plan.UploadID+"/complete", nil, want)
			return response.Header().Get("ETag")
		}
		current := save("Clara rules", initial, http.StatusNoContent)
		save("stale instructions", initial, http.StatusPreconditionFailed)
		if read := fixture.request(t, "one", http.MethodGet, endpoint, nil, http.StatusOK); read.Body.String() != "Clara rules" || read.Header().Get("ETag") != current {
			t.Fatalf("presigned upload readback = %q (%v)", read.Body, read.Header())
		}
		save("", current, http.StatusNoContent)
		if got := fixture.request(t, "one", http.MethodGet, endpoint, nil, http.StatusOK).Body.String(); got != "" {
			t.Fatalf("cleared instructions returned %q", got)
		}
	})
	t.Run("complete rechecks the current content limit", func(t *testing.T) {
		verifyTypedUpload(t, fixture, func(body string, setPDF func(int64)) {
			plan := prepare(t, `{"kind":"file","path":"/unnamed"}`, len(body), "")
			stage(t, plan, body, http.StatusOK)
			setPDF(int64(len(body)) - 1)
			endpoint := route + "/" + plan.UploadID + "/complete"
			failed := fixture.request(t, "one", http.MethodPost, endpoint, nil, http.StatusRequestEntityTooLarge)
			if failed.Header().Get("Clara-File-Kind") != "pdf" {
				t.Fatalf("missing file type: %v", failed.Header())
			}
			if _, err := fixture.app.Blobs.Stat(ctx, "one", "/unnamed"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("partially published: %v", err)
			}
			setPDF(testPDFLimit)
			fixture.request(t, "one", http.MethodPost, endpoint, nil, http.StatusNoContent)
		})
	})
}

// Use small byte boundaries here. Both transports share the same fixture.
const testPDFLimit = 64
const testPDFSize = 40
const testFileLimit = 32

func testPDFBody(size int) string {
	const header = "%PDF-1.7\n"
	return header + strings.Repeat("p", size-len(header))
}

func TestTypedFileRelay(t *testing.T) {
	fixture := testLibrary(t, 0)
	verifyTypedUpload(t, fixture, func(body string, _ func(int64)) {
		const endpoint = "/api/transfers/uploads"
		prepare := func(size, want int) *httptest.ResponseRecorder {
			data := []byte(fmt.Sprintf(`{"target":{"kind":"file","path":"/unnamed"},"size":%d,"kindHint":"pdf"}`, size))
			return fixture.request(t, "one", http.MethodPost, endpoint, data, want)
		}
		var plan transferUploadPlan
		if err := json.Unmarshal(prepare(len(body), http.StatusOK).Body.Bytes(), &plan); err != nil {
			t.Fatal(err)
		}
		fixture.request(t, "one", plan.Method, plan.URL, []byte(body), http.StatusNoContent)
		fixture.request(t, "one", http.MethodPut, "/api/files?path=/exact", []byte(testPDFBody(testPDFLimit)), http.StatusNoContent)
		for _, resp := range []*httptest.ResponseRecorder{
			prepare(testPDFLimit+1, http.StatusRequestEntityTooLarge),
			fixture.request(t, "one", http.MethodPut, "/api/files?path=/overflow", []byte(testPDFBody(testPDFLimit+1)), http.StatusRequestEntityTooLarge),
		} {
			if resp.Header().Get("Clara-File-Limit") != fmt.Sprint(testPDFLimit) || resp.Header().Get("Clara-File-Kind") != "pdf" {
				t.Fatalf("wrong limit: %v", resp.Header())
			}
		}
	})
}

func verifyTypedUpload(t *testing.T, fixture libraryFixture, upload func(string, func(int64))) {
	t.Helper()
	ctx := t.Context()
	initial := runtimesettings.Defaults()
	initial.Storage.MaxFileBytes = testFileLimit
	initial.Overrides.PDFBytes = testPDFLimit
	settings, err := runtimesettings.OpenWithDefaults(ctx, fixture.app.Auth.DB, initial)
	if err != nil {
		t.Fatal(err)
	}
	store := fixture.app.Blobs
	store.UseRuntimeSettings(settings)
	setPDF := func(n int64) {
		t.Helper()
		if _, err := settings.Update(ctx, audit.Actor{Identity: "admin"}, settings.Current().Revision, func(next *runtimesettings.Values) error { next.Overrides.PDFBytes = n; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	body := testPDFBody(testPDFSize)
	upload(body, setPDF)
	files := agentfs.Files{Store: store, Account: "one"}
	source, err := files.ReadFileSource(ctx, "local:///mnt/space/unnamed", 0)
	if err != nil || string(source.Data) != body || source.Kind != "pdf" {
		t.Fatalf("read received file: %d bytes, %v", len(source.Data), err)
	}
	source.Data = nil
	if err := files.ValidateFileSource(ctx, source, 0); err != nil {
		t.Fatal(err)
	}
	setPDF(0)
	if _, err := files.Open(ctx, "local:///mnt/space/unnamed"); !errors.Is(err, blob.ErrTreeLimit) {
		t.Fatalf("reset left streamed content available: %v", err)
	}
	if err := files.ValidateFileSource(ctx, source, 0); !errors.Is(err, agentfs.ErrFileSourceTooLarge) {
		t.Fatalf("reset left cached source available: %v", err)
	}
	setPDF(testPDFLimit)
	if err := store.Rename(ctx, "one", "/unnamed", "/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	renamed, err := files.ReadFileSource(ctx, "local:///mnt/space/renamed.txt", 0)
	if err != nil || renamed.Kind != "pdf" {
		t.Fatalf("renamed file: %q, %v", renamed.Kind, err)
	}
	if err := store.Write(ctx, "one", "/renamed.txt", []byte(strings.Repeat("a", testFileLimit+1)), 0600, false, true); !errors.Is(err, blob.ErrTreeLimit) {
		t.Fatalf("text inherited the old PDF limit: %v", err)
	}
	if err := store.Write(ctx, "one", "/renamed.txt", []byte("text"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := files.ValidateFileSource(ctx, renamed, 0); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("replacement reused stale content: %v", err)
	}
}
