package blob

import (
	"context"
	"strconv"
	"testing"
	"time"

	"clara/internal/selected/sharing/cloud"
	"clara/internal/testutil"
)

func createTestShareLink(t *testing.T, ctx context.Context, store *Store, entryID, role string) sharing.ShareLink {
	t.Helper()
	link, err := store.CreateShareLink(ctx, "one", sharing.ShareTarget{EntryID: entryID}, sharing.ShareLinkOptions{Role: role}, testutil.ShareLinkBox(t))
	if err != nil {
		t.Fatal(err)
	}
	return link
}

func acceptTestShareLink(t *testing.T, ctx context.Context, store *Store, link sharing.ShareLink) {
	t.Helper()
	if result, err := store.AcceptShareLink(ctx, "two", link.Token, link.Role); err != nil || result.Status != sharing.ShareLinkAlreadyJoined {
		t.Fatalf("accept share link: %+v, %v", result, err)
	}
}

func TestLibraryFolderSharingDirection(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	team, err := s.CreateLibraryNode(ctx, "one", "folder", "Team", "root")
	check(err)
	child, err := s.CreateLibraryNode(ctx, "one", "folder", "Nested", team.ID)
	check(err)
	direction := func(actor, id, want string) {
		t.Helper()
		entry, err := s.LibraryEntry(ctx, actor, id)
		check(err)
		if entry.Sharing != want {
			t.Fatalf("%s sees %s sharing = %q, want %q", actor, entry.Name, entry.Sharing, want)
		}
	}
	direction("one", team.ID, "")
	target := sharing.ShareTarget{EntryID: team.ID}
	link, err := s.CreateShareLink(ctx, "one", target, sharing.ShareLinkOptions{Role: ShareEditor, MaxAccounts: 1}, testutil.ShareLinkBox(t))
	check(err)
	direction("one", team.ID, "outgoing")
	acceptTestShareLink(t, ctx, s, link)
	direction("one", team.ID, "outgoing")
	direction("two", team.ID, "incoming")
	direction("one", child.ID, "")
	direction("two", child.ID, "")
	nested := createTestShareLink(t, ctx, s, child.ID, ShareViewer)
	acceptTestShareLink(t, ctx, s, nested)
	check(s.RevokeShareLink(ctx, "one", sharing.ShareTarget{EntryID: child.ID}, nested.ID))
	direction("one", child.ID, "outgoing")
	direction("two", child.ID, "incoming")
	check(s.RemoveMember(ctx, "one", child.ID, "two"))
	direction("one", child.ID, "")
	direction("two", child.ID, "")
	check(s.RemoveMember(ctx, "one", team.ID, "two"))
	direction("one", team.ID, "")
	temporary := createTestShareLink(t, ctx, s, team.ID, ShareViewer)
	direction("one", team.ID, "outgoing")
	id, err := strconv.ParseInt(temporary.ID, 10, 64)
	check(err)
	check(db.ShareLink.UpdateOneID(id).SetExpiresAt(time.Now().Add(-time.Minute).UnixMilli()).Exec(ctx))
	direction("one", team.ID, "")
}

func TestStorageShareLinkTrashAndExpiration(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const source, label = "/invited-\xff.txt", "invited-\uFFFD.txt"
	check(store.Write(ctx, "one", source, []byte("test"), 0600, false, false))
	entry, err := store.Stat(ctx, "one", source)
	check(err)
	link := createTestShareLink(t, ctx, store, entry.ID, ShareViewer)
	preview := func(want string) {
		t.Helper()
		value, err := store.PreviewShareLink(ctx, "", link.Token)
		if err != nil || value.Status != want || value.EntryID != "" {
			t.Fatalf("anonymous preview = %+v, %v, want %s", value, err, want)
		}
		if want == sharing.ShareLinkActive && value.Name != label {
			t.Fatalf("anonymous preview filename = %q, want %q", value.Name, label)
		}
	}
	trash := func() string {
		t.Helper()
		check(store.Remove(ctx, "one", entry.Path, false))
		items, err := store.ListTrash(ctx, "one", "", 1)
		if err != nil || len(items) != 1 {
			t.Fatalf("trash = %+v, %v", items, err)
		}
		return items[0].ID
	}
	preview(sharing.ShareLinkActive)
	trashed := trash()
	preview(sharing.ShareLinkInvalid)
	check(store.RestoreTrash(ctx, "one", trashed))
	preview(sharing.ShareLinkActive)
	acceptTestShareLink(t, ctx, store, link)
	if shared, err := store.ListShared(ctx, "two"); err != nil || len(shared) != 1 || shared[0].Name != label {
		t.Fatalf("shared file names = %+v, %v", shared, err)
	}
	check(store.RemoveMember(ctx, "one", entry.ID, "two"))
	linkID, err := strconv.ParseInt(link.ID, 10, 64)
	check(err)
	check(db.ShareLink.UpdateOneID(linkID).SetExpiresAt(time.Now().Add(-time.Minute).UnixMilli()).Exec(ctx))
	preview(sharing.ShareLinkExpired)
	if result, err := store.AcceptShareLink(ctx, "two", link.Token, link.Role); err != nil || result.Status != sharing.ShareLinkExpired {
		t.Fatalf("accept expired link = %+v, %v", result, err)
	}
	check(store.PurgeTrash(ctx, "one", trash()))
	preview(sharing.ShareLinkInvalid)
	if count, err := db.ShareLink.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("purged links = %d, %v", count, err)
	}
	if count, err := db.ShareLinkClaim.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("purged claims = %d, %v", count, err)
	}
	if count, err := db.ShareLinkRemoval.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("purged member removals = %d, %v", count, err)
	}
}
