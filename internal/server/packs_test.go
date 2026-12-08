package server

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"clara/internal/blob"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func createLibraryPack(t *testing.T, fixture libraryFixture, actor string, kind blob.Scope, name string) libraryPack {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"kind":%q,"name":%q}`, kind, name))
	response := fixture.request(t, actor, http.MethodPost, "/api/library/packs", body, http.StatusCreated)
	var pack libraryPack
	if err := json.Unmarshal(response.Body.Bytes(), &pack); err != nil || pack.EntryID == "" || pack.Kind != kind || pack.Name != name || pack.Role != "owner" {
		t.Fatalf("create pack = %s, %v", response.Body.String(), err)
	}
	return pack
}

func invitePackMember(t *testing.T, fixture libraryFixture, pack libraryPack, role string) {
	t.Helper()
	if _, err := fixture.app.InviteStorageMember(t.Context(), wikiRequest(fixture, "one", &v1.InviteStorageMemberRequest{
		EntryId: pack.EntryID, Email: "two@library.test", Role: role,
	})); err != nil {
		t.Fatal(err)
	}
}

func TestLibrarySharedSkillPack(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	ctx := t.Context()
	pack := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Team writing")
	base := "/api/library/packs/" + pack.EntryID
	archive := func(name string) []byte {
		return fixtureZip(t, archiveFile{"review/SKILL.md", "---\nname: " + name + "\n---\nReview this document.\n", 0})
	}
	zipRoute := base + "/zip?name=writing.zip"
	fixture.request(t, "one", http.MethodPost, zipRoute, archive("Review"), http.StatusNoContent)
	fixture.request(t, "one", http.MethodPost, "/api/library/skills?name=review.zip", archive("Personal review"), http.StatusNoContent)
	legacy, err := fixture.app.Blobs.Scope(blob.Skills).Stat(ctx, "one", "/review")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.app.InviteStorageMember(ctx, wikiRequest(fixture, "one", &v1.InviteStorageMemberRequest{
		EntryId: legacy.ID, Email: "two@library.test", Role: "viewer",
	})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("single skill invite = %v", err)
	}
	invitePackMember(t, fixture, pack, "viewer")
	fixture.request(t, "two", http.MethodGet, base+"/items", nil, http.StatusNotFound)
	catalog := func(actor string) []*v1.Skill {
		t.Helper()
		var entries []*v1.Skill
		if err := fixture.app.streamSkills(ctx, actor, func(batch []*v1.Skill) error {
			entries = append(entries, batch...)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return entries
	}
	if entries := catalog("two"); len(entries) != 0 {
		t.Fatalf("pending invite exposes skills: %v", entries)
	}
	if _, err := fixture.app.RespondToStorageInvite(ctx, wikiRequest(fixture, "two", &v1.RespondToStorageInviteRequest{
		EntryId: pack.EntryID, Accept: true,
	})); err != nil {
		t.Fatal(err)
	}
	if entries := catalog("two"); len(entries) != 1 || entries[0].Name != "Review" || entries[0].PackName != pack.Name ||
		entries[0].Path != "/mnt/shared/"+pack.EntryID+"/review/SKILL.md" {
		t.Fatalf("accepted pack catalog = %v", entries)
	}
	if entries := catalog("one"); len(entries) != 2 || entries[0].Path == entries[1].Path {
		t.Fatalf("independent and pack skills catalog = %v", entries)
	}
	fixture.request(t, "two", http.MethodPost, zipRoute, archive("Update"), http.StatusForbidden)
	if _, err := fixture.app.UpdateStorageMember(ctx, wikiRequest(fixture, "one", &v1.UpdateStorageMemberRequest{
		EntryId: pack.EntryID, AccountId: "two", Role: "editor",
	})); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "two", http.MethodPatch, base, []byte(`{"name":"Other"}`), http.StatusForbidden)
	updated := archive("Edited review")
	response := fixture.request(t, "two", http.MethodPost, zipRoute, updated, http.StatusConflict)
	var conflict skillConflicts
	if err := json.Unmarshal(response.Body.Bytes(), &conflict); err != nil || conflict.Revision == "" || len(conflict.Conflicts) != 1 || conflict.Conflicts[0] != "review" {
		t.Fatalf("conflict = %s, %v", response.Body.String(), err)
	}
	fixture.request(t, "two", http.MethodPost, zipRoute+"&revision="+conflict.Revision, updated, http.StatusNoContent)
	if entries := catalog("two"); len(entries) != 1 || entries[0].Name != "Edited review" {
		t.Fatalf("live edit missing from catalog: %v", entries)
	}
	response = fixture.request(t, "one", http.MethodGet, base+"/history", nil, http.StatusOK)
	var history struct {
		Changes []struct {
			ActorName string
			Operation string
			Paths     []string
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &history); err != nil || len(history.Changes) != 3 ||
		history.Changes[0].ActorName != "two" || history.Changes[0].Operation != "import" || !slices.Contains(history.Changes[0].Paths, "/review") {
		t.Fatalf("pack history = %s, %v", response.Body.String(), err)
	}
	fixture.request(t, "one", http.MethodPatch, base, []byte(`{"name":"Renamed"}`), http.StatusNoContent)
	if entries := catalog("two"); len(entries) != 1 || entries[0].PackName != "Renamed" {
		t.Fatalf("rename lost shared catalog: %v", entries)
	}
	if err := fixture.app.Blobs.SharedWrite(ctx, "two", pack.EntryID, "/draft/notes.md", []byte("Draft notes"), 0600, true, false, ""); err != nil {
		t.Fatal(err)
	}
	download := prepareTestDownload(t, fixture, "two", fmt.Sprintf(`{"target":{"kind":"pack_zip","entryId":%q},"purpose":"download"}`, pack.EntryID))
	response = fixture.request(t, "", http.MethodGet, download.URL, nil, http.StatusOK)
	if entries := readPackZip(t, response.Body.Bytes()); !bytes.Contains(entries["review/SKILL.md"], []byte("Edited review")) {
		t.Fatalf("shared export = %v", entries)
	}
	imported := createLibraryPack(t, fixture, "one", blob.SkillPacks, "Imported")
	fixture.request(t, "one", http.MethodPost, "/api/library/packs/"+imported.EntryID+"/zip?name=team.zip", response.Body.Bytes(), http.StatusNoContent)
	if body, _, err := fixture.app.Blobs.PackReadVersion(ctx, "one", imported.EntryID, "/draft/notes.md"); err != nil || string(body) != "Draft notes" {
		t.Fatalf("draft skill round trip = %q, %v", body, err)
	}
	if _, err := fixture.app.RemoveStorageMember(ctx, wikiRequest(fixture, "one", &v1.StorageMemberKey{EntryId: pack.EntryID, AccountId: "two"})); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "", http.MethodGet, download.URL, nil, http.StatusNotFound)
	fixture.request(t, "two", http.MethodGet, base+"/history", nil, http.StatusNotFound)
	if entries := catalog("two"); len(entries) != 0 {
		t.Fatalf("revoked pack remains visible: %v", entries)
	}
}

func TestLibraryStickerPackArchiveAndTransfer(t *testing.T) {
	fixture := testLibrary(t, 0)
	pack := createLibraryPack(t, fixture, "one", blob.StickerPacks, "Reactions")
	base := "/api/library/packs/" + pack.EntryID
	image, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	if err != nil {
		t.Fatal(err)
	}
	zipRoute := base + "/zip?name=reactions.zip"
	archive := fixtureZip(t, archiveFile{"faces/hi.gif", string(image), 0})
	fixture.request(t, "one", http.MethodPost, zipRoute, archive, http.StatusNoContent)
	if contentType := fixture.request(t, "one", http.MethodGet, base+"/file?path=/faces/hi.gif&preview=1", nil, http.StatusOK).Header().Get("Content-Type"); contentType != "image/gif" {
		t.Fatalf("sticker preview = %s", contentType)
	}
	bad := fixtureZip(t, archiveFile{"bad.gif", "not an image", 0}, archiveFile{"other.gif", string(image), 0})
	fixture.request(t, "one", http.MethodPost, zipRoute, bad, http.StatusUnsupportedMediaType)
	fixture.request(t, "one", http.MethodGet, base+"/file?path=/other.gif", nil, http.StatusNotFound)
	const personal = "/api/library/stickers/file?path=/local.gif"
	fixture.request(t, "one", http.MethodPut, personal, image, http.StatusNoContent)
	fixture.request(t, "one", http.MethodPost, base+"/transfer", []byte(`{"paths":["/local.gif"],"move":true}`), http.StatusNoContent)
	fixture.request(t, "one", http.MethodGet, personal, nil, http.StatusNotFound)
	transfer := fixture.request(t, "one", http.MethodPost, "/api/transfers/uploads", []byte(fmt.Sprintf(
		`{"target":{"kind":"pack_sticker","entryId":%q,"path":"/wave.gif"},"size":%d}`, pack.EntryID, len(image))), http.StatusOK)
	var plan transferUploadPlan
	if err := json.Unmarshal(transfer.Body.Bytes(), &plan); err != nil || plan.Mode != "relay" {
		t.Fatalf("pack sticker relay plan = %s, %v", transfer.Body, err)
	}
	fixture.request(t, "one", plan.Method, plan.URL, image, http.StatusNoContent)
	response := fixture.request(t, "one", http.MethodGet, base+"/zip", nil, http.StatusOK)
	entries := readPackZip(t, response.Body.Bytes())
	for _, name := range []string{"faces/hi.gif", "local.gif", "wave.gif"} {
		if !bytes.Equal(entries[name], image) {
			t.Fatalf("export member %s missing or changed", name)
		}
	}
	other := createLibraryPack(t, fixture, "one", blob.StickerPacks, "Imported")
	otherRoute := "/api/library/packs/" + other.EntryID
	fixture.request(t, "one", http.MethodPost, otherRoute+"/zip?name=reactions.zip", response.Body.Bytes(), http.StatusNoContent)
	file := otherRoute + "/file?path=" + url.QueryEscape("/faces/hi.gif")
	fixture.request(t, "one", http.MethodGet, file, nil, http.StatusOK)
}

func readPackZip(t *testing.T, body []byte) map[string][]byte {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	entries := make(map[string][]byte, len(archive.File))
	for _, file := range archive.File {
		if file.Mode().IsDir() {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		entries[file.Name], err = io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	return entries
}
