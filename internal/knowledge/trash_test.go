package knowledge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"testing"
	"time"

	"clara/internal/blob"
	"clara/internal/testutil/postgresfixture"
	"clara/internal/testutil/sharefixture"
)

func TestKnowledgeTrashPermissionsAndPurge(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { verifyKnowledgeTrashPermissions(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verifyKnowledgeTrashPermissions(t, postgresfixture.DSN(t)) })
}

func verifyKnowledgeTrashPermissions(t *testing.T, databaseURL string) {
	ctx := t.Context()
	service := wikiFixture(t, databaseURL, 4096)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	space, err := service.CreateSpace(ctx, "owner", "\u56e2\u961f\u77e5\u8bc6\u5e93", "")
	must(err)
	for account, role := range map[string]string{"editor": RoleEditor, "viewer": RoleViewer, "other": RoleEditor} {
		link := sharefixture.Create(t, ctx, service.Blobs, "owner", blob.ShareTarget{SpaceID: space.ID}, role)
		if account != "other" {
			sharefixture.Accept(t, ctx, service.Blobs, account, link)
		}
	}
	parent, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: "\u7236\u9875\u9762", Markdown: "# \u7236\u9875\u9762\n"})
	must(err)
	child, err := service.CreatePage(ctx, "editor", space.ID, CreatePageInput{Title: "\u5b50\u9875\u9762", Markdown: "# \u5b50\u9875\u9762\n"})
	must(err)
	must(service.DB.WikiPage.UpdateOneID(child.ID).SetParentID(parent.ID).Exec(ctx))
	child, err = service.UpdatePage(ctx, "editor", space.ID, child.ID, UpdatePageInput{
		Title: child.Title, BaseRevision: child.Revision, BaseMetadataRevision: &child.MetadataRevision,
	})
	must(err)
	must(service.DeletePage(ctx, "editor", space.ID, parent.ID))
	if active, err := service.GetPage(ctx, "editor", space.ID, child.ID); err != nil || active.ParentID != "" || active.Markdown != child.Markdown {
		t.Fatalf("legacy page after former parent is trashed = %+v, %v", active, err)
	}
	must(service.DeletePage(ctx, "editor", space.ID, child.ID))
	archived, err := service.CreateSpace(ctx, "owner", "\u5f85\u5220\u9664\u7684\u8d44\u6599\u7a7a\u95f4", "")
	must(err)
	archivedPage, err := service.CreatePage(ctx, "owner", archived.ID, CreatePageInput{
		Title: "\u5df2\u5220\u9664\u7a7a\u95f4\u91cc\u7684\u9875\u9762", Markdown: "\u8fd9\u9875\u4f1a\u968f\u8d44\u6599\u7a7a\u95f4\u4e00\u8d77\u6e05\u9664\u3002",
	})
	must(err)
	must(service.DeletePage(ctx, "owner", archived.ID, archivedPage.ID))
	must(service.DeleteSpace(ctx, "owner", archived.ID))

	assertTrash := func(actor string, wanted ...string) TrashList {
		t.Helper()
		list, err := service.ListTrash(ctx, actor, "")
		must(err)
		keys := make([]string, 0, len(list.Items))
		for _, item := range list.Items {
			keys = append(keys, item.position().id)
		}
		slices.Sort(keys)
		slices.Sort(wanted)
		if list.NextCursor != "" || !slices.Equal(keys, wanted) {
			t.Fatalf("%s trash = %+v, want IDs %v", actor, list, wanted)
		}
		return list
	}
	for _, item := range assertTrash("owner", parent.ID, child.ID, archived.ID).Items {
		if !item.CanPurge || item.DeletedAt <= 0 {
			t.Fatalf("owner item = %+v", item)
		}
	}
	for _, item := range assertTrash("editor", parent.ID, child.ID).Items {
		if item.CanPurge || item.SpaceName != space.Name {
			t.Fatalf("editor item = %+v", item)
		}
	}
	assertTrash("viewer")
	assertTrash("other")
	if list, err := service.SearchTrash(ctx, "viewer", "页面", ""); err != nil || len(list.Items) != 0 {
		t.Fatalf("viewer search = %+v, %v", list, err)
	}
	if err := service.RestorePage(ctx, "viewer", space.ID, parent.ID); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("viewer restore = %v", err)
	}
	if err := service.PurgeTrash(ctx, "editor", space.ID, parent.ID); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("editor purge = %v", err)
	}
	if err := service.PurgeTrash(ctx, "owner", space.ID, ""); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("purge active space = %v", err)
	}
	must(service.RestoreSpace(ctx, "owner", archived.ID))
	assertTrash("owner", parent.ID, child.ID, archivedPage.ID)
	must(service.DeleteSpace(ctx, "owner", archived.ID))
	must(service.RestorePage(ctx, "editor", space.ID, parent.ID))
	if err := service.PurgeTrash(ctx, "owner", space.ID, parent.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("purge active page = %v", err)
	}
	must(service.DeletePage(ctx, "editor", space.ID, parent.ID))
	must(service.PurgeTrash(ctx, "owner", space.ID, parent.ID))
	assertTrash("owner", child.ID, archived.ID)
	must(service.RestorePage(ctx, "editor", space.ID, child.ID))
	if page, err := service.GetPage(ctx, "editor", space.ID, child.ID); err != nil || page.ParentID != "" || page.Markdown != child.Markdown {
		t.Fatalf("restored child = %+v, %v", page, err)
	}
	if stored, err := service.DB.WikiPage.Get(ctx, child.ID); err != nil || stored.ParentID != parent.ID {
		t.Fatalf("stored legacy relationship = %+v, %v", stored, err)
	}

	private, err := service.CreateSpace(ctx, "editor", "\u7f16\u8f91\u8005\u81ea\u6709\u7a7a\u95f4", "")
	must(err)
	must(service.DeleteSpace(ctx, "editor", private.ID))
	must(service.DeletePage(ctx, "editor", space.ID, child.ID))
	must(service.ClearTrash(ctx, "editor"))
	assertTrash("editor", child.ID)
	assertTrash("owner", child.ID, archived.ID)
	must(service.RestorePage(ctx, "editor", space.ID, child.ID))
	must(service.ClearTrash(ctx, "owner"))
	assertTrash("owner")
	if usage, err := service.Blobs.Usage(ctx, "owner"); err != nil || usage != storageSize(t, service, spaceDocumentPath(space.ID))+storageSize(t, service, pageDocumentPath(space.ID, child.ID)) {
		t.Fatalf("owner usage after purge and clear = %d, %v", usage, err)
	}
}

func TestKnowledgeTrashMixedPaginationAndClear(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { verifyKnowledgeTrashPagination(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verifyKnowledgeTrashPagination(t, postgresfixture.DSN(t)) })
}

func verifyKnowledgeTrashPagination(t *testing.T, databaseURL string) {
	ctx := t.Context()
	service := wikiFixture(t, databaseURL, 4096)
	space, err := service.CreateSpace(ctx, "owner", "\u8d44\u6599\u7a7a\u95f4", "")
	if err != nil {
		t.Fatal(err)
	}
	deletedAt := time.Now().Add(-time.Minute).UnixMilli()
	createPage := func(pageID string, deletedAt int64) {
		t.Helper()
		if err := service.DB.WikiPage.Create().SetID(pageID).SetSpaceID(space.ID).SetTitle("搜索 " + pageID).
			SetDescription("").SetTags([]string{}).SetDocument(json.RawMessage(`{}`)).
			SetCreatedAt(deletedAt).SetUpdatedAt(deletedAt).SetDeletedAt(deletedAt).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	const extraPerType = 5
	const quantity = pageSize + extraPerType
	wanted := make([]string, 0, 2*quantity+1)
	for i := range quantity {
		pageID := fmt.Sprintf("page-%03d", i)
		createPage(pageID, deletedAt)
		wanted = append(wanted, pageID)
	}
	for i := range quantity {
		spaceID := fmt.Sprintf("space-%03d", i)
		if err := service.DB.WikiSpace.Create().SetID(spaceID).SetOwnerID("owner").SetName(spaceID).
			SetDescription("").SetCreatedAt(deletedAt).SetUpdatedAt(deletedAt).SetDeletedAt(deletedAt).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		wanted = append(wanted, spaceID)
	}
	createPage("earlier", deletedAt-1)
	createPage("active", 0)
	expiredAt := deletedAt - service.Blobs.TrashRetention().Milliseconds()
	createPage("expired-page", expiredAt)
	if err := service.DB.WikiSpace.Create().SetID("expired-space").SetOwnerID("owner").SetName("\u5df2\u8fc7\u671f\u7a7a\u95f4").
		SetDescription("").SetCreatedAt(expiredAt).SetUpdatedAt(expiredAt).SetDeletedAt(expiredAt).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	wanted = append(wanted, "earlier")

	var got []string
	var cursor string
	for _, size := range []int{pageSize, pageSize, 2*extraPerType + 1} {
		list, err := service.ListTrash(ctx, "owner", cursor)
		if err != nil || len(list.Items) != size {
			t.Fatalf("page size = %d, want %d, %v", len(list.Items), size, err)
		}
		for _, item := range list.Items {
			got = append(got, item.position().id)
		}
		cursor = list.NextCursor
		if size == pageSize {
			if cursor == "" {
				t.Fatal("missing next cursor")
			}
			if _, err := service.ListTrash(ctx, "editor", cursor); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("cursor from a different account = %v", err)
			}
		}
	}
	if cursor != "" || !slices.Equal(got, wanted) {
		t.Fatalf("trash pages = %v, next cursor %q, want %v", got, cursor, wanted)
	}
	firstSearch, err := service.SearchTrash(ctx, "owner", " 搜索 PAGE- ", "")
	if err != nil || len(firstSearch.Items) != pageSize || firstSearch.NextCursor == "" {
		t.Fatalf("first search page size = %d, cursor %q, %v", len(firstSearch.Items), firstSearch.NextCursor, err)
	}
	lastSearch, err := service.SearchTrash(ctx, "owner", "搜索 PAGE-", firstSearch.NextCursor)
	if err != nil || len(lastSearch.Items) != extraPerType || lastSearch.NextCursor != "" || lastSearch.Items[0].PageID != wanted[pageSize] {
		t.Fatalf("last search page = %+v, %v", lastSearch, err)
	}
	if _, err := service.SearchTrash(ctx, "owner", "空间", firstSearch.NextCursor); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("search cursor from a different query = %v", err)
	}
	if err := service.RestorePage(ctx, "owner", space.ID, "expired-page"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("restore expired page = %v", err)
	}
	if err := service.RestoreSpace(ctx, "owner", "expired-space"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("restore expired space = %v", err)
	}
	if err := service.ClearTrash(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if list, err := service.ListTrash(ctx, "owner", ""); err != nil || len(list.Items) != 0 {
		t.Fatalf("remaining trash = %+v, %v", list, err)
	}
	if _, err := service.DB.WikiPage.Get(ctx, "active"); err != nil {
		t.Fatalf("clearing trash removed the active page: %v", err)
	}
}
