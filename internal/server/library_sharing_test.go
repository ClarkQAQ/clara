package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

func TestLibraryRecipientRemovesDirectShares(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		fixture := testLibraryWithStore(t, config.Env{
			DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20,
		}, database)
		if err := testutil.Account(ctx, database, "three", "three@library.test"); err != nil {
			t.Fatal(err)
		}
		token, err := fixture.app.Auth.Issue(ctx, "three")
		if err != nil {
			t.Fatal(err)
		}
		fixture.token["three"] = token
		host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
		t.Cleanup(host.Close)
		sharing := cloudv1connect.NewSharingServiceClient(host.Client(), host.URL+"/api/rpc")
		storage := cloudv1connect.NewAccountStorageServiceClient(host.Client(), host.URL+"/api/rpc")

		const fileContents = "owner's notes"
		fixture.request(t, "one", http.MethodPut, "/api/files?path=/team/notes.txt", []byte(fileContents), http.StatusNoContent)
		fixture.request(t, "one", http.MethodPut, "/api/files?path=/team/agenda.txt", []byte("agenda"), http.StatusNoContent)
		entryID := func(path string) string {
			t.Helper()
			entry, err := fixture.app.Blobs.Stat(ctx, "one", path)
			if err != nil {
				t.Fatal(err)
			}
			return entry.ID
		}
		folderID, fileID, inheritedID := entryID("/team"), entryID("/team/notes.txt"), entryID("/team/agenda.txt")
		folderLink := createTestShareLink(t, sharing, fixture, &v1.ShareTarget{EntryId: folderID}, "editor")
		fileTarget := &v1.ShareTarget{EntryId: fileID}
		fileLink, err := sharing.CreateShareLink(ctx, wikiRequest(fixture, "one", &v1.CreateShareLinkRequest{
			Target: fileTarget, Options: &v1.ShareLinkOptions{Role: "viewer", MaxAccounts: 2},
		}))
		if err != nil {
			t.Fatal(err)
		}
		preview, err := sharing.PreviewShareLink(ctx, connect.NewRequest(&v1.PreviewShareLinkRequest{Token: fileLink.Msg.Token}))
		if err != nil || preview.Msg.Status != "active" || preview.Msg.OwnerName != "" {
			t.Fatalf("public invitation shows extra owner details: %v, %v", preview, err)
		}
		acceptTestShareLink(t, sharing, fixture, folderLink, "two")
		acceptTestShareLink(t, sharing, fixture, fileLink.Msg, "two")
		acceptTestShareLink(t, sharing, fixture, fileLink.Msg, "three")

		catalog := func(actor, query string) []blob.LibraryEntry {
			t.Helper()
			res := fixture.request(t, actor, http.MethodGet, "/api/library/entries?"+query, nil, http.StatusOK)
			var page blob.LibraryPage
			if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
			return page.Entries
		}
		shares := func(actor string) []*v1.StorageShare {
			t.Helper()
			res, err := storage.ListSharedStorage(ctx, wikiRequest(fixture, actor, &v1.StorageEmpty{}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.Entries
		}
		find := func(entries []blob.LibraryEntry, id string) blob.LibraryEntry {
			t.Helper()
			index := slices.IndexFunc(entries, func(item blob.LibraryEntry) bool { return item.ID == id })
			if index < 0 {
				t.Fatalf("library entry %s missing from %+v", id, entries)
			}
			return entries[index]
		}
		checkOwnerLabel := func(want string) {
			t.Helper()
			catalogEntries := catalog("two", "owner=shared")
			for _, id := range []string{folderID, fileID, inheritedID} {
				if got := find(catalogEntries, id).OwnerName; got != want {
					t.Errorf("library entry %s owner = %q, want %q", id, got, want)
				}
			}
			entries := shares("two")
			if len(entries) != 2 {
				t.Fatalf("received shares = %v, want folder and directly shared file", entries)
			}
			for _, entry := range entries {
				if entry.OwnerName != want {
					t.Errorf("received share %s owner = %q, want %q", entry.EntryId, entry.OwnerName, want)
				}
			}
		}
		checkOwnerLabel("one")
		members, err := storage.ListStorageMembers(ctx, wikiRequest(fixture, "one", &v1.StorageEntryKey{EntryId: folderID}))
		if err != nil || len(members.Msg.Members) != 2 {
			t.Fatalf("list members: %v, %v", members, err)
		}
		for _, member := range members.Msg.Members {
			if member.Name != member.AccountId || member.Email != member.Name+"@library.test" {
				t.Errorf("member name and email: %v", member)
			}
		}
		fixture.request(t, "two", http.MethodPut, "/api/storage/shared/"+folderID+"?path=/draft.txt", []byte("draft"), http.StatusNoContent)
		input := []byte(`{"kind":"folder","name":"Drafts","parentId":"` + folderID + `"}`)
		fixture.request(t, "two", http.MethodPost, "/api/library/entry", input, http.StatusCreated)
		draftID, draftsID := entryID("/team/draft.txt"), entryID("/team/Drafts")
		for _, actor := range []string{"one", "two"} {
			entries := catalog(actor, "parentId="+folderID)
			for _, id := range []string{draftID, draftsID} {
				entry := find(entries, id)
				if entry.OwnerID != "one" || entry.CreatorID != "two" || entry.CreatorName != "two" || entry.Sharing != "" {
					t.Errorf("editor-created entry for %s: %+v", actor, entry)
				}
			}
			if original := find(entries, inheritedID); original.CreatorID != "one" || original.CreatorName != "one" {
				t.Errorf("owner-created entry for %s: %+v", actor, original)
			}
		}
		if err := database.Account.UpdateOneID("two").SetDisplayName("Editor").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if draft := find(catalog("one", "q=draft"), draftID); draft.CreatorName != "Editor" || draft.Role != "owner" {
			t.Errorf("creator label in search: %+v", draft)
		}
		if err := database.Account.UpdateOneID("one").SetDisplayName("Clara Examples").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		checkOwnerLabel("Clara Examples")
		if err := database.Account.UpdateOneID("one").SetDisplayName("").ClearEmail().SetNostrPubkey(strings.Repeat("7ac1e029", 8)).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		checkOwnerLabel("7ac1e029")
		if got := find(catalog("two", "parentId="+folderID), inheritedID).CreatorName; got != "7ac1e029" {
			t.Fatalf("key-only creator name = %q", got)
		}
		if err := database.Account.UpdateOneID("one").ClearNostrPubkey().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		checkOwnerLabel("one")

		items := catalog("two", "owner=shared")
		if folder, file, inherited := find(items, folderID), find(items, fileID), find(items, inheritedID); !folder.CanRemoveShare ||
			!file.CanRemoveShare || file.ShareID != folderID || file.Role != "editor" || inherited.CanRemoveShare {
			t.Fatalf("incorrect remove-share actions: folder %+v, direct %+v, inherited %+v", folder, file, inherited)
		}
		if ownerFile := find(catalog("one", "owner=mine"), fileID); ownerFile.CanRemoveShare {
			t.Fatalf("owner can remove incoming sharing: %+v", ownerFile)
		}
		remove := func(id string) {
			t.Helper()
			_, err := storage.RemoveStorageMember(ctx, wikiRequest(fixture, "two", &v1.StorageMemberKey{EntryId: id, AccountId: "two"}))
			if err != nil {
				t.Fatal(err)
			}
		}
		remove(fileID)
		if items := shares("two"); len(items) != 1 || items[0].EntryId != folderID {
			t.Fatalf("direct share still listed after removal: %v", items)
		}
		if file := find(catalog("two", "owner=shared"), fileID); file.CanRemoveShare || file.ShareID != folderID {
			t.Fatalf("inherited access should survive direct removal: %+v", file)
		}
		remove(folderID)
		if visible, received := catalog("two", "owner=shared"), shares("two"); len(visible) != 0 || len(received) != 0 {
			t.Fatalf("removed shares still visible: catalog %+v, received %v", visible, received)
		}
		content := "/api/library/content?id=" + fileID
		fixture.request(t, "two", http.MethodGet, content, nil, http.StatusNotFound)
		for _, actor := range []string{"one", "three"} {
			if res := fixture.request(t, actor, http.MethodGet, content, nil, http.StatusOK); res.Body.String() != fileContents {
				t.Errorf("%s lost access to the original file: %q", actor, res.Body.String())
			}
		}
		acceptTestShareLink(t, sharing, fixture, fileLink.Msg, "two")
		fixture.request(t, "two", http.MethodGet, content, nil, http.StatusOK)
		links, err := sharing.ListShareLinks(ctx, wikiRequest(fixture, "one", fileTarget))
		if err != nil || len(links.Msg.Links) != 1 || links.Msg.Links[0].UsedAccounts != 2 {
			t.Fatalf("accepting the invite again used another seat: %v, %v", links, err)
		}
	})
}
