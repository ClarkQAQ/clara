package server

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/auth"
	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

type archiveFile struct {
	name, body string
	mode       fs.FileMode
}

func fixtureZip(t *testing.T, files ...archiveFile) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	for _, file := range files {
		header := zip.FileHeader{Name: file.name}
		header.SetMode(file.mode | 0644)
		entry, err := writer.CreateHeader(&header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(file.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

type libraryFixture struct {
	app   *Server
	token map[string]string
}

func testLibrary(t *testing.T, quota int64) libraryFixture {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20, QuotaStorageBytes: quota, SessionTTL: time.Hour}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return testLibraryWithStore(t, cfg, database)
}

func testLibraryWithStore(t *testing.T, cfg config.Env, database *entstore.Store) libraryFixture {
	t.Helper()
	ctx := t.Context()
	if cfg.SecretsConfigKey == "" {
		cfg.SecretsConfigKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	}
	store, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	app := &Server{Auth: auth.Service{DB: database, Config: cfg}, Blobs: store, Log: slog.Default()}
	fixture := libraryFixture{app: app, token: make(map[string]string)}
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@library.test"); err != nil {
			t.Fatal(err)
		}
		token, err := app.Auth.Issue(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		fixture.token[account] = token
	}
	return fixture
}

func (f libraryFixture) request(t *testing.T, account, method, route string, body []byte, want int) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, route, bytes.NewReader(body)).WithContext(t.Context())
	if token := f.token[account]; token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	f.app.Handler(f.app.Auth.Config).ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s %s: got %d, want %d (%q)", method, route, response.Code, want, response.Body.String())
	}
	return response
}

func TestLibraryRejectsRetiredStandaloneResources(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	pack := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Writing")
	for _, request := range []struct{ method, route string }{
		{http.MethodGet, "/api/library/skills"},
		{http.MethodPost, "/api/library/skills?name=writing.zip"},
		{http.MethodDelete, "/api/library/skills?id=writing"},
		{http.MethodGet, "/api/library/skills/zip?id=writing"},
		{http.MethodGet, "/api/library/stickers"},
		{http.MethodPut, "/api/library/stickers/file?path=/hello.gif"},
		{http.MethodGet, "/api/library/stickers/file?path=/hello.gif&preview=1"},
		{http.MethodPost, "/api/library/packs/" + pack.EntryID + "/transfer"},
	} {
		fixture.request(t, "one", request.method, request.route, nil, http.StatusNotFound)
	}
	for _, target := range []transferTarget{
		{Kind: "skills_zip", IDs: []string{"writing"}, Name: "writing.zip"},
		{Kind: "sticker", Path: "/hello.gif"},
	} {
		request, err := json.Marshal(map[string]any{"target": target, "purpose": "download"})
		if err != nil {
			t.Fatal(err)
		}
		fixture.request(t, "one", http.MethodPost, "/api/transfers/downloads", request, http.StatusBadRequest)
		request, err = json.Marshal(map[string]any{"target": target, "size": 1})
		if err != nil {
			t.Fatal(err)
		}
		fixture.request(t, "one", http.MethodPost, "/api/transfers/uploads", request, http.StatusBadRequest)
		ticket, err := fixture.app.signDownloadTicket(downloadTicket{
			Account: "one", Target: target, Purpose: "download", Expiry: time.Now().Add(time.Minute).Unix(),
		})
		if err != nil {
			t.Fatal(err)
		}
		fixture.request(t, "", http.MethodGet, ticket, nil, http.StatusNotFound)
	}
}

func TestLibrarySkillPackZipBatchAndStaleReplacement(t *testing.T) {
	fixture := testLibrary(t, 192)
	pack := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Writing")
	base := "/api/library/packs/" + pack.EntryID
	route := base + "/zip?name=writing.zip"
	initial := fixtureZip(t, archiveFile{"SKILL.md", "initial rules", 0}, archiveFile{"obsolete.txt", "old", 0})
	fixture.request(t, "one", http.MethodPost, route, initial, 204)
	batch := fixtureZip(t, archiveFile{"writing/SKILL.md", "new rules", 0}, archiveFile{"layout/SKILL.md", "layout rules", 0}, archiveFile{"layout/assets/example.txt", "example", 0})
	conflict := func(endpoint string, archive []byte) skillConflicts {
		t.Helper()
		var result skillConflicts
		response := fixture.request(t, "one", http.MethodPost, endpoint, archive, 409)
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Conflicts) != 1 || result.Conflicts[0] != "writing" || result.Revision == "" {
			t.Fatalf("invalid conflicts: %+v %v", result, err)
		}
		return result
	}
	first := conflict(route, batch)
	store := fixture.app.Blobs
	if err := store.Scope(blob.SkillPacks).Write(t.Context(), "one", "/Writing/writing/obsolete.txt", []byte("edited meanwhile"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	second := conflict(route+"&revision="+first.Revision, batch)
	if first.Revision == second.Revision {
		t.Fatal("changed tree did not invalidate confirmation")
	}
	if _, err := store.PackStat(t.Context(), "one", pack.EntryID, "/layout"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stale request installed a new package: %v", err)
	}
	fixture.request(t, "one", http.MethodPost, route+"&revision="+second.Revision, batch, 204)
	if _, err := store.PackStat(t.Context(), "one", pack.EntryID, "/writing/obsolete.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("overwrite left a stale file: %v", err)
	}
	export := fixture.request(t, "one", http.MethodGet, base+"/zip?id=writing&id=layout", nil, 200)
	fixture.request(t, "two", http.MethodGet, base+"/zip?id=writing", nil, 404)
	imported := createLibraryPack(t, fixture, "two", blob.SkillPacks, "Writing")
	fixture.request(t, "two", http.MethodPost, "/api/library/packs/"+imported.EntryID+"/zip?name=writing.zip", export.Body.Bytes(), 204)
	body, _, err := store.PackReadVersion(t.Context(), "two", imported.EntryID, "/layout/assets/example.txt")
	if err != nil || string(body) != "example" {
		t.Fatalf("ZIP round trip: %q %v", body, err)
	}
	overQuota := fixtureZip(t, archiveFile{"writing/SKILL.md", "replacement", 0}, archiveFile{"large/SKILL.md", strings.Repeat("x", 200), 0})
	confirmation := conflict(route, overQuota)
	fixture.request(t, "one", http.MethodPost, route+"&revision="+confirmation.Revision, overQuota, 507)
	body, _, err = store.PackReadVersion(t.Context(), "one", pack.EntryID, "/writing/SKILL.md")
	if err != nil || string(body) != "new rules" {
		t.Fatalf("failed import replaced original: %q %v", body, err)
	}
	if _, err := store.PackStat(t.Context(), "one", pack.EntryID, "/large"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed import created another package: %v", err)
	}
	fixture.request(t, "one", http.MethodDelete, base+"/items?path=/writing&recursive=1", nil, 204)
	if trash, err := fixture.app.Blobs.ListTrash(t.Context(), "one", "", 10); err != nil || len(trash) != 0 {
		t.Fatalf("special deletion was recycled: %+v %v", trash, err)
	}
}

func TestLibraryRejectsUnsafeSkillArchives(t *testing.T) {
	fixture := testLibrary(t, 0)
	pack := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Safety")
	route := "/api/library/packs/" + pack.EntryID + "/zip?name=sample.zip"
	manifest := archiveFile{"sample/SKILL.md", "valid body", 0}
	for _, file := range []archiveFile{
		{"../escape.txt", "escape", 0}, {"/absolute", "escape", 0}, {`sample\escape`, "escape", 0},
		{"sample/link", "../../outside", fs.ModeSymlink}, manifest, {"unrelated.txt", "wrong layout", 0},
	} {
		t.Run(file.name, func(t *testing.T) {
			fixture.request(t, "one", http.MethodPost, route, fixtureZip(t, manifest, file), 400)
		})
	}
	fixture.request(t, "one", http.MethodPost, route, fixtureZip(t, manifest, archiveFile{"sample/large", strings.Repeat("x", (1<<20)+1), 0}), 413)
}

func TestLibrarySpecialVisibilityAndStickerPreview(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.request(t, "", http.MethodGet, "/api/library/instructions", nil, 401)
	fixture.request(t, "one", http.MethodPut, "/api/library/instructions", []byte("private rule"), 204)
	if got := fixture.request(t, "two", http.MethodGet, "/api/library/instructions", nil, 200).Body.String(); got != "" {
		t.Fatalf("account instructions leaked: %q", got)
	}
	fixture.request(t, "one", http.MethodGet, "/api/files?path=/AGENTS.md", nil, 404)
	fixture.request(t, "one", http.MethodPut, "/api/files?path=/AGENTS.md", []byte("ordinary file"), 204)
	if got := fixture.request(t, "one", http.MethodGet, "/api/library/instructions", nil, 200).Body.String(); got != "private rule" {
		t.Fatalf("ordinary file overwrote instructions: %q", got)
	}
	fixture.request(t, "one", http.MethodDelete, "/api/library/instructions", nil, 405)
	pack := createLibraryPack(t, fixture, "one", blob.StickerPacks, "Reactions")
	base := "/api/library/packs/" + pack.EntryID
	sticker := base + "/file?path=/fun.gif"
	fixture.request(t, "one", http.MethodPut, sticker, []byte("<svg onload='alert(1)'/>"), 415)
	image, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	if err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "one", http.MethodPut, sticker, image, 204)
	fixture.request(t, "one", http.MethodPut, sticker, image, 409)
	if got := fixture.request(t, "one", http.MethodGet, sticker+"&preview=1", nil, 200).Header().Get("Content-Type"); got != "image/gif" {
		t.Fatalf("preview format: %q", got)
	}
	fixture.request(t, "two", http.MethodGet, sticker, nil, 404)
	fixture.request(t, "one", http.MethodGet, "/api/files?path=/fun.gif", nil, 404)
	fixture.request(t, "one", http.MethodDelete, base+"/items?path=/fun.gif", nil, 204)
	fixture.request(t, "one", http.MethodDelete, "/api/files?path=/AGENTS.md", nil, 204)
	trash, err := fixture.app.ListTrash(t.Context(), preferenceRequest(&v1.ListTrashRequest{}, fixture.token["one"]))
	if err != nil || len(trash.Msg.Items) != 1 || trash.Msg.Items[0].Path != "/AGENTS.md" || trash.Msg.RetentionMillis != (168*time.Hour).Milliseconds() {
		t.Fatalf("trash: %v %v", trash, err)
	}
	id := trash.Msg.Items[0].Id
	if _, err := fixture.app.RestoreTrash(t.Context(), preferenceRequest(&v1.RestoreTrashRequest{Id: id}, fixture.token["two"])); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign restore: %v", err)
	}
	if _, err := fixture.app.RestoreTrash(t.Context(), preferenceRequest(&v1.RestoreTrashRequest{Id: id}, fixture.token["one"])); err != nil {
		t.Fatal(err)
	}
	if got := fixture.request(t, "one", http.MethodGet, "/api/files?path=/AGENTS.md", nil, 200).Body.String(); got != "ordinary file" {
		t.Fatalf("ordinary restore: %q", got)
	}
}
