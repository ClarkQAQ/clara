package server

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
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

	"clara/internal/apipath"
	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/ent/file"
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
	pack := createLibraryPack(t, fixture, "one", blob.StickerPacks, "Private stickers")
	image, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	if err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "one", http.MethodPut, "/api/library/packs/"+pack.EntryID+"/file?path=/private.gif", image, http.StatusNoContent)
	sticker := fmt.Sprintf(`{"target":{"kind":"pack_sticker","entryId":%q,"path":"/private.gif","name":"图片.gif"},"purpose":"download"}`, pack.EntryID)
	fixture.request(t, "two", http.MethodPost, "/api/transfers/downloads", []byte(sticker), http.StatusNotFound)
	fixture.request(t, "one", http.MethodPost, "/api/transfers/downloads", []byte(`{"target":{"kind":"file","path":"/private.gif"},"purpose":"download"}`), http.StatusNotFound)
	transfer := prepareTestDownload(t, fixture, "one", sticker)
	if transfer.Size != int64(len(image)) {
		t.Fatalf("download size = %d", transfer.Size)
	}
	request := httptest.NewRequest(http.MethodGet, transfer.URL, nil).WithContext(t.Context())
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
	text := fixture.request(t, "", http.MethodGet, memory.URL, nil, http.StatusOK)
	if text.Body.String() != "private note" || text.Header().Get("ETag") != `"`+memory.Revision+`"` || text.Header().Get("Content-Type") != "text/plain; charset=utf-8" || text.Header().Get("Content-Disposition") != "" {
		t.Fatalf("read ticket = %q %v", text.Body, text.Header())
	}
}

func TestTransferDownloadInstructionsBackupAvailability(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	const readInstructions = `{"target":{"kind":"instructions"},"purpose":"read"}`
	const downloadBackup = `{"target":{"kind":"instructions_backup"},"purpose":"download"}`
	const backupPath = "/api/library/instructions?backup=1"
	const legacyText = "# Legacy instructions\n"
	const activeText = "# Current instructions\n"

	empty := prepareTestDownload(t, fixture, "one", readInstructions)
	if empty.BackupAvailable || empty.Size != 0 {
		t.Fatalf("fresh instructions read plan = %+v", empty)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		fixture.request(t, "one", method, backupPath, nil, http.StatusNotFound)
	}
	fixture.request(t, "one", http.MethodPost, "/api/transfers/downloads", []byte(downloadBackup), http.StatusNotFound)

	store := fixture.app.Blobs.Scope(blob.Instructions)
	ctx := t.Context()
	if err := store.Write(ctx, "one", blob.InstructionsPath, []byte(legacyText), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	count, err := fixture.app.Auth.DB.Client.File.Update().
		Where(file.AccountIDEQ("one"), file.KindEQ(string(blob.Instructions))).
		SetKind(string(blob.LegacyInstructions)).Save(ctx)
	if err != nil || count != 1 {
		t.Fatalf("seeding legacy backup changed %d rows: %v", count, err)
	}
	if err := store.Write(ctx, "one", blob.InstructionsPath, []byte(activeText), 0600, false, true); err != nil {
		t.Fatal(err)
	}

	current := prepareTestDownload(t, fixture, "one", readInstructions)
	if !current.BackupAvailable {
		t.Fatal("owner's instructions read plan does not advertise the backup")
	}
	if body := fixture.request(t, "", http.MethodGet, current.URL, nil, http.StatusOK).Body.String(); body != activeText {
		t.Fatalf("instructions read ticket returned %q", body)
	}
	resident := prepareTestDownload(t, fixture, "one", `{"target":{"kind":"resident_instructions"},"purpose":"read"}`)
	if resident.BackupAvailable || resident.Size != 0 {
		t.Fatalf("fresh resident instructions read plan = %+v", resident)
	}
	other := prepareTestDownload(t, fixture, "two", readInstructions)
	if other.BackupAvailable {
		t.Fatal("other account's instructions read plan advertises the backup")
	}
	fixture.request(t, "two", http.MethodPost, "/api/transfers/downloads", []byte(downloadBackup), http.StatusNotFound)

	fixture.request(t, "one", http.MethodHead, backupPath, nil, http.StatusOK)
	fixture.request(t, "one", http.MethodPut, backupPath, []byte("replacement"), http.StatusMethodNotAllowed)
	backup := prepareTestDownload(t, fixture, "one", downloadBackup)
	response := fixture.request(t, "", http.MethodGet, backup.URL, nil, http.StatusOK)
	if response.Body.String() != legacyText || response.Header().Get("Content-Disposition") != "attachment; filename=AGENTS.legacy.md" {
		t.Fatalf("backup download = %q %v", response.Body, response.Header())
	}
}

func TestSkillPackExportTicketBindsTreeVersion(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	pack := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Writing")
	store := fixture.app.Blobs.Scope(blob.SkillPacks)
	if err := store.Write(t.Context(), "one", "/Writing/folder/SKILL.md", []byte("first"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	request := fmt.Sprintf(`{"target":{"kind":"pack_zip","entryId":%q,"ids":["folder"]},"purpose":"download"}`, pack.EntryID)
	transfer := prepareTestDownload(t, fixture, "one", request)
	if err := store.Write(t.Context(), "one", "/Writing/folder/SKILL.md", []byte("second"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusNotFound)
	transfer = prepareTestDownload(t, fixture, "one", request)
	response := fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusOK)
	if response.Header().Get("Content-Type") != "application/zip" || !strings.Contains(response.Header().Get("Content-Disposition"), "folder.zip") {
		t.Fatalf("archive headers = %v", response.Header())
	}
	archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := archive.Open("folder/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	body, err := io.ReadAll(entry)
	if err != nil || string(body) != "second" {
		t.Fatalf("archive entry = %q %v", body, err)
	}
}

func TestSkillPackExportLargeSelection(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	pack := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Writing")
	store := fixture.app.Blobs.Scope(blob.SkillPacks)
	ids := make([]string, 100)
	for i := range ids {
		ids[i] = fmt.Sprintf("%03d-%s", i, strings.Repeat("a", 72))
		if err := store.Write(t.Context(), "one", "/Writing/"+ids[i]+"/SKILL.md", []byte(ids[i]), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Write(t.Context(), "one", "/Writing/other/SKILL.md", []byte("other"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	request := fmt.Sprintf(`{"target":{"kind":"pack_zip","entryId":%q,"ids":%s},"purpose":"download"}`, pack.EntryID, encoded)
	transfer := prepareTestDownload(t, fixture, "one", strings.Repeat(" ", 128<<10)+request)
	response := fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusOK)
	archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		body, err := fs.ReadFile(archive, id+"/SKILL.md")
		if err != nil || string(body) != id {
			t.Fatalf("selected skill %q = %q, %v", id, body, err)
		}
	}
	if _, err := archive.Open("other/SKILL.md"); err == nil {
		t.Fatal("unselected skill in archive")
	}
	if err := fixture.app.Blobs.CleanTransfers(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusNotFound)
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
		request := httptest.NewRequest(http.MethodGet, transfer.URL, nil).WithContext(t.Context())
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
		request := httptest.NewRequest(http.MethodGet, media.URL, nil).WithContext(t.Context())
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
	request := httptest.NewRequest(http.MethodGet, transfer.URL, nil).WithContext(t.Context())
	request.Header.Set("Range", "bytes=0-2")
	response := httptest.NewRecorder()
	fixture.app.Handler(cfg).ServeHTTP(response, request)
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "corrupt") {
		t.Fatalf("corrupted range response = %d %q", response.Code, response.Body)
	}
}
