package knowledge

import (
	"errors"
	"io/fs"
	"sync"
	"testing"

	"clara-cloud/internal/testutil/postgresfixture"
)

func operationPointer[T any](value T) *T {
	return &value
}

func TestKnowledgeMutationReceiptsAndVersions(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseKnowledgeMutations(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { exerciseKnowledgeMutations(t, postgresfixture.DSN(t)) })
}

func TestKnowledgeOperationReceiptsFollowAccountLifecycle(t *testing.T) {
	for _, database := range []string{"SQLite", "PostgreSQL"} {
		t.Run(database, func(t *testing.T) {
			dsn := ""
			if database == "PostgreSQL" {
				dsn = postgresfixture.DSN(t)
			}
			s := wikiFixture(t, dsn, 0)
			ctx := t.Context()
			if _, err := s.Mutate(ctx, "owner", "account-owned-operation", Mutation{Action: "create_space", Name: operationPointer("\u8d26\u53f7\u8d44\u6599")}); err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Account.DeleteOneID("owner").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if count, err := s.DB.WikiOperation.Query().Count(ctx); err != nil || count != 0 {
				t.Fatalf("deleted account left %d operation receipts: %v", count, err)
			}
		})
	}
}

func exerciseKnowledgeMutations(t *testing.T, dsn string) {
	t.Helper()
	ctx := t.Context()
	s := wikiFixture(t, dsn, 1<<20)
	create := Mutation{Action: "create_space", Name: operationPointer("\u5de5\u5177\u7a7a\u95f4"), Description: operationPointer("\u521d\u59cb\u8bf4\u660e")}
	var results [2]MutationResult
	var failures [2]error
	var group sync.WaitGroup
	for i := range results {
		group.Go(func() { results[i], failures[i] = s.Mutate(ctx, "owner", "create-space", create) })
	}
	group.Wait()
	for _, err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if results[0] != results[1] || results[0].SpaceID == "" {
		t.Fatalf("concurrent create was not reused: %+v", results)
	}
	spaceID := results[0].SpaceID
	if count, err := s.DB.WikiSpace.Query().Count(ctx); err != nil || count != 1 {
		t.Fatalf("duplicate spaces: %d, %v", count, err)
	}
	create.Name = operationPointer("\u4e0d\u540c\u7684\u8bf7\u6c42")
	if _, err := s.Mutate(ctx, "owner", "create-space", create); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed request reused receipt: %v", err)
	}
	if _, _, err := s.MutationReceipt(ctx, "other", "create-space"); !errors.Is(err, ErrConflict) {
		t.Fatalf("foreign receipt accepted: %v", err)
	}
	update := Mutation{Action: "update_space", SpaceID: spaceID, Name: operationPointer("\u4fee\u6539\u540e\u7684\u7a7a\u95f4"), BaseMetadataRevision: operationPointer(int64(0))}
	changed, err := s.Mutate(ctx, "owner", "update-space", update)
	if err != nil || changed.MetadataRevision != 1 {
		t.Fatalf("space metadata revision: %+v, %v", changed, err)
	}
	if replay, err := s.Mutate(ctx, "owner", "update-space", update); err != nil || replay != changed {
		t.Fatalf("space update replayed: %+v, %v", replay, err)
	}
	if _, err := s.Mutate(ctx, "owner", "stale-space", update); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale metadata overwritten: %v", err)
	}
	if _, found, err := s.MutationReceipt(ctx, "owner", "stale-space"); err != nil || found {
		t.Fatalf("failed update left receipt: %v, %v", found, err)
	}
	page, err := s.Mutate(ctx, "owner", "create-page", Mutation{Action: "create_page", SpaceID: spaceID, Title: operationPointer("\u6839\u9875\u9762"), Markdown: "\u6b63\u6587\n"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.Mutate(ctx, "owner", "create-child", Mutation{Action: "create_page", SpaceID: spaceID, ParentID: &page.PageID, Title: operationPointer("\u5b50\u9875\u9762")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mutate(ctx, "owner", "cycle", Mutation{Action: "move_page", SpaceID: spaceID, PageID: page.PageID, ParentID: &child.PageID, BaseMetadataRevision: operationPointer(int64(0))}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("parent cycle accepted: %v", err)
	}
	if _, err := s.Mutate(ctx, "owner", "trash-parent", Mutation{Action: "trash_page", SpaceID: spaceID, PageID: page.PageID, BaseMetadataRevision: operationPointer(int64(0))}); !errors.Is(err, ErrNotEmpty) {
		t.Fatalf("parent with active child trashed: %v", err)
	}
	page, err = s.Mutate(ctx, "owner", "rename-page", Mutation{Action: "update_page", SpaceID: spaceID, PageID: page.PageID, Title: operationPointer("\u6539\u540d\u9875\u9762"), BaseMetadataRevision: operationPointer(int64(0))})
	if err != nil || page.MetadataRevision != 1 || page.Revision != 0 {
		t.Fatalf("metadata changed content revision: %+v, %v", page, err)
	}
	if _, err := s.Mutate(ctx, "owner", "stale-page", Mutation{Action: "update_page", SpaceID: spaceID, PageID: page.PageID, Title: operationPointer("\u8fc7\u65f6\u6539\u540d"), BaseMetadataRevision: operationPointer(int64(0))}); !errors.Is(err, ErrConflict) {
		t.Fatalf("page metadata conflict not detected: %v", err)
	}
	moved, err := s.Mutate(ctx, "owner", "move-child", Mutation{Action: "move_page", SpaceID: spaceID, PageID: child.PageID, ParentID: operationPointer(""), BaseMetadataRevision: operationPointer(int64(0))})
	if err != nil || moved.MetadataRevision != 1 {
		t.Fatalf("move failed: %+v, %v", moved, err)
	}
	trash, err := s.Mutate(ctx, "owner", "trash-page", Mutation{Action: "trash_page", SpaceID: spaceID, PageID: page.PageID, BaseMetadataRevision: &page.MetadataRevision})
	if err != nil || !trash.Deleted {
		t.Fatalf("trash failed: %+v, %v", trash, err)
	}
	if _, err := s.GetPage(ctx, "owner", spaceID, page.PageID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("trashed page readable: %v", err)
	}
	restored, err := s.Mutate(ctx, "owner", "restore-page", Mutation{Action: "restore_page", SpaceID: spaceID, PageID: page.PageID, BaseMetadataRevision: &trash.MetadataRevision})
	if err != nil || restored.Deleted || restored.MetadataRevision != 3 {
		t.Fatalf("restore failed: %+v, %v", restored, err)
	}
	if _, err := s.InviteMember(ctx, "owner", spaceID, "editor@example.test", RoleEditor); err != nil {
		t.Fatal(err)
	}
	if err := s.RespondInvitation(ctx, "editor", spaceID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InviteMember(ctx, "owner", spaceID, "viewer@example.test", RoleViewer); err != nil {
		t.Fatal(err)
	}
	if err := s.RespondInvitation(ctx, "viewer", spaceID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mutate(ctx, "editor", "editor-space-update", Mutation{Action: "update_space", SpaceID: spaceID, Name: operationPointer("\u8d8a\u6743"), BaseMetadataRevision: operationPointer(int64(1))}); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("editor changed owner metadata: %v", err)
	}
	if _, err := s.Mutate(ctx, "viewer", "viewer-page-create", Mutation{Action: "create_page", SpaceID: spaceID, Title: operationPointer("\u8d8a\u6743")}); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("viewer created a page: %v", err)
	}
	if _, err := s.Mutate(ctx, "editor", "editor-page-create", Mutation{Action: "create_page", SpaceID: spaceID, Title: operationPointer("\u534f\u4f5c\u8005\u9875\u9762")}); err != nil {
		t.Fatal(err)
	}
	trashSpace, err := s.Mutate(ctx, "owner", "trash-space", Mutation{Action: "trash_space", SpaceID: spaceID, BaseMetadataRevision: operationPointer(int64(1))})
	if err != nil || !trashSpace.Deleted {
		t.Fatalf("space trash: %+v, %v", trashSpace, err)
	}
	if _, err := s.Mutate(ctx, "owner", "restore-space", Mutation{Action: "restore_space", SpaceID: spaceID, BaseMetadataRevision: &trashSpace.MetadataRevision}); err != nil {
		t.Fatal(err)
	}
}
