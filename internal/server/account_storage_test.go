package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
)

func TestAccountStorageSharingAndDownloadRevocation(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	workspace := clarav1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
	storage := clarav1connect.NewAccountStorageServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx := t.Context()

	fixture.request(t, "one", http.MethodPut, "/api/files?path=/team/notes.txt", []byte("owner file"), http.StatusNoContent)
	files, err := workspace.ListFiles(ctx, wikiRequest(fixture, "one", &v1.ListFilesRequest{}))
	if err != nil || len(files.Msg.Files) != 1 || files.Msg.Files[0].EntryId == "" {
		t.Fatalf("owner library: %v, %v", files, err)
	}
	entryID := files.Msg.Files[0].EntryId
	resource := "/api/storage/shared/" + entryID + "?path=" + url.QueryEscape("/notes.txt")
	key := &v1.SharedStoragePath{EntryId: entryID, Path: "/"}
	fixture.request(t, "two", http.MethodGet, resource, nil, http.StatusNotFound)
	if _, err := storage.InviteStorageMember(ctx, wikiRequest(fixture, "one", &v1.InviteStorageMemberRequest{
		EntryId: entryID, Email: "two@library.test", Role: "viewer",
	})); err != nil {
		t.Fatal(err)
	}
	invitations, err := storage.ListStorageInvitations(ctx, wikiRequest(fixture, "two", &v1.StorageEmpty{}))
	if err != nil || len(invitations.Msg.Invitations) != 1 || invitations.Msg.Invitations[0].EntryId != entryID {
		t.Fatalf("invitations: %v, %v", invitations, err)
	}
	if _, err := storage.ListSharedStorageChildren(ctx, wikiRequest(fixture, "two", key)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("pending member listed children: %v", err)
	}
	if _, err := storage.RespondToStorageInvite(ctx, wikiRequest(fixture, "two", &v1.RespondToStorageInviteRequest{
		EntryId: entryID, Accept: true,
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.MoveFile(ctx, wikiRequest(fixture, "one", &v1.MoveFileRequest{From: "/team", To: "/renamed"})); err != nil {
		t.Fatal(err)
	}
	children, err := storage.ListSharedStorageChildren(ctx, wikiRequest(fixture, "two", key))
	if err != nil || len(children.Msg.Entries) != 1 || children.Msg.Entries[0].Path != "/notes.txt" {
		t.Fatalf("shared folder after renaming: %v, %v", children, err)
	}
	if got := fixture.request(t, "two", http.MethodGet, resource, nil, http.StatusOK); got.Body.String() != "owner file" {
		t.Fatalf("shared file contents: %q", got.Body.String())
	}
	fixture.request(t, "two", http.MethodPut, "/api/storage/shared/"+entryID+"?path=/new.txt", []byte("viewer edit"), http.StatusForbidden)
	if _, err := storage.UpdateStorageMember(ctx, wikiRequest(fixture, "one", &v1.UpdateStorageMemberRequest{
		EntryId: entryID, AccountId: "two", Role: "editor",
	})); err != nil {
		t.Fatal(err)
	}
	watchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	watch, err := storage.WatchStorageEntry(watchCtx, wikiRequest(fixture, "two", &v1.WatchStorageEntryRequest{EntryId: entryID}))
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	if !watch.Receive() || !watch.Msg().GetReset_() {
		t.Fatalf("missing initial change cursor: %v", watch.Err())
	}
	fixture.request(t, "two", http.MethodPut, "/api/storage/shared/"+entryID+"?path=/new.txt", []byte("editor edit"), http.StatusNoContent)
	if !watch.Receive() || len(watch.Msg().Changes) != 1 || watch.Msg().Changes[0].Path != "/new.txt" {
		t.Fatalf("missing shared file change: %v, %v", watch.Msg(), watch.Err())
	}
	if got := fixture.request(t, "one", http.MethodGet, "/api/files?path=/renamed/new.txt", nil, http.StatusOK); got.Body.String() != "editor edit" {
		t.Fatalf("shared edit did not reach owner: %q", got.Body.String())
	}
	request, err := json.Marshal(map[string]any{"purpose": "download", "target": transferTarget{Kind: "shared", EntryID: entryID, Path: "/notes.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	prepared := fixture.request(t, "two", http.MethodPost, "/api/transfers/downloads", request, http.StatusOK)
	var ticket transferDownloadResponse
	if err := json.Unmarshal(prepared.Body.Bytes(), &ticket); err != nil || ticket.URL == "" {
		t.Fatalf("download ticket: %s, %v", prepared.Body.String(), err)
	}
	fixture.request(t, "", http.MethodGet, ticket.URL, nil, http.StatusOK)
	if _, err := storage.RemoveStorageMember(ctx, wikiRequest(fixture, "one", &v1.StorageMemberKey{
		EntryId: entryID, AccountId: "two",
	})); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "two", http.MethodGet, resource, nil, http.StatusNotFound)
	fixture.request(t, "", http.MethodGet, ticket.URL, nil, http.StatusNotFound)
	if watch.Receive() || connect.CodeOf(watch.Err()) != connect.CodeNotFound {
		t.Fatalf("revoked entry watcher remained active: %v", watch.Err())
	}
}

func TestAccountStorageSharesAgentsFolderWithPrivateChildren(t *testing.T) {
	fixture := testLibrary(t, 0)
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	workspace := clarav1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
	storage := clarav1connect.NewAccountStorageServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx := t.Context()
	const root = "/.agents"
	const regular = "/.agents-notes"
	privateFiles := []string{"/projects/project.txt", "/outputs/output.txt", "/MEMORY.md"}
	for _, name := range privateFiles {
		fixture.request(t, "one", http.MethodPut, "/api/files?path="+root+name, []byte("private"), http.StatusNoContent)
	}
	fixture.request(t, "one", http.MethodPut, "/api/files?path="+root+"/notes.txt", []byte("shareable notes"), http.StatusNoContent)
	fixture.request(t, "one", http.MethodPut, "/api/files?path="+regular+"/file.txt", []byte("shareable"), http.StatusNoContent)

	var rootID string
	for _, term := range []string{"", ".agents"} {
		result, err := workspace.ListFiles(ctx, wikiRequest(fixture, "one", &v1.ListFilesRequest{Term: term}))
		if err != nil {
			t.Fatal(err)
		}
		var rootListed, regularListed bool
		for _, entry := range result.Msg.Files {
			switch entry.Path {
			case root:
				rootListed = true
				rootID = entry.EntryId
				if rootID == "" {
					t.Error("agents folder has no sharing ID")
				}
			case root + "/projects", root + "/projects/project.txt", root + "/outputs", root + "/outputs/output.txt", root + "/MEMORY.md":
				if entry.EntryId != "" {
					t.Errorf("private entry %q has a sharing ID", entry.Path)
				}
			case regular:
				regularListed = true
				if entry.EntryId == "" {
					t.Errorf("regular path %q has no sharing ID", entry.Path)
				}
			}
		}
		if !rootListed || !regularListed {
			t.Errorf("term %q did not return both directories: %v", term, result.Msg.Files)
		}
	}
	if _, err := storage.ListStorageMembers(ctx, wikiRequest(fixture, "one", &v1.StorageEntryKey{EntryId: rootID})); err != nil {
		t.Fatalf("owner cannot open agents folder sharing: %v", err)
	}
	if _, err := storage.InviteStorageMember(ctx, wikiRequest(fixture, "one", &v1.InviteStorageMemberRequest{
		EntryId: rootID, Email: "two@library.test", Role: "editor",
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.RespondToStorageInvite(ctx, wikiRequest(fixture, "two", &v1.RespondToStorageInviteRequest{
		EntryId: rootID, Accept: true,
	})); err != nil {
		t.Fatal(err)
	}
	children, err := storage.ListSharedStorageChildren(ctx, wikiRequest(fixture, "two", &v1.SharedStoragePath{EntryId: rootID, Path: "/"}))
	if err != nil || len(children.Msg.Entries) != 1 || children.Msg.Entries[0].Path != "/notes.txt" {
		t.Fatalf("shared agents folder children: %v, %v", children, err)
	}
	resource := "/api/storage/shared/" + rootID + "?path="
	if got := fixture.request(t, "two", http.MethodGet, resource+"/notes.txt", nil, http.StatusOK).Body.String(); got != "shareable notes" {
		t.Fatalf("shared file contents: %q", got)
	}
	fixture.request(t, "two", http.MethodPut, resource+"/new.txt", []byte("new notes"), http.StatusNoContent)
	for _, name := range privateFiles {
		fixture.request(t, "two", http.MethodGet, resource+url.QueryEscape(name), nil, http.StatusNotFound)
	}
	fixture.request(t, "two", http.MethodPut, resource+"/projects/new.txt", []byte("invalid edit"), http.StatusNotFound)
	project, err := fixture.app.Blobs.Stat(ctx, "one", root+"/projects")
	if err != nil {
		t.Fatal(err)
	}
	projectKey := &v1.StorageEntryKey{EntryId: project.ID}
	if _, err := storage.ListStorageMembers(ctx, wikiRequest(fixture, "one", projectKey)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("owner can manage private project sharing: %v", err)
	}
	if _, err := storage.ListStorageMembers(ctx, wikiRequest(fixture, "two", projectKey)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("recipient can detect private project directory: %v", err)
	}
}
