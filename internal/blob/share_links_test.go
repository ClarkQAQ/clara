package blob

import (
	"context"
	"strconv"
	"testing"
	"time"

	"clara/internal/testutil"
)

func createTestShareLink(t *testing.T, ctx context.Context, store *Store, entryID, role string) ShareLink {
	t.Helper()
	link, err := store.CreateShareLink(ctx, "one", ShareTarget{EntryID: entryID}, ShareLinkOptions{Role: role}, testutil.ShareLinkBox(t))
	if err != nil {
		t.Fatal(err)
	}
	return link
}

func acceptTestShareLink(t *testing.T, ctx context.Context, store *Store, link ShareLink) {
	t.Helper()
	if result, err := store.AcceptShareLink(ctx, "two", link.Token, link.Role); err != nil || result.Status != ShareLinkAlreadyJoined {
		t.Fatalf("accept share link: %+v, %v", result, err)
	}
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
		if err != nil || value.Status != want || value.EntryID != "" || value.SpaceID != "" {
			t.Fatalf("anonymous preview = %+v, %v, want %s", value, err, want)
		}
		if want == ShareLinkActive && value.Name != label {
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
	preview(ShareLinkActive)
	trashed := trash()
	preview(ShareLinkInvalid)
	check(store.RestoreTrash(ctx, "one", trashed))
	preview(ShareLinkActive)
	acceptTestShareLink(t, ctx, store, link)
	if shared, err := store.ListShared(ctx, "two"); err != nil || len(shared) != 1 || shared[0].Name != label {
		t.Fatalf("shared file names = %+v, %v", shared, err)
	}
	check(store.RemoveMember(ctx, "one", entry.ID, "two"))
	linkID, err := strconv.ParseInt(link.ID, 10, 64)
	check(err)
	check(db.ShareLink.UpdateOneID(linkID).SetExpiresAt(time.Now().Add(-time.Minute).UnixMilli()).Exec(ctx))
	preview(ShareLinkExpired)
	if result, err := store.AcceptShareLink(ctx, "two", link.Token, link.Role); err != nil || result.Status != ShareLinkExpired {
		t.Fatalf("accept expired link = %+v, %v", result, err)
	}
	check(store.PurgeTrash(ctx, "one", trash()))
	preview(ShareLinkInvalid)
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
