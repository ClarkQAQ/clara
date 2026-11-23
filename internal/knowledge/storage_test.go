package knowledge

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
)

func TestWikiImageSourcePreservesAttachmentNameAndRechecksMembership(t *testing.T) {
	ctx := t.Context()
	service := wikiFixture(t, "", 0)
	space, err := service.CreateSpace(ctx, "owner", "Manuals", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: "Runbook"})
	if err != nil {
		t.Fatal(err)
	}
	asset, err := service.UploadAttachment(ctx, "owner", space.ID, page.ID, "\u622a\u56fe.png", strings.NewReader("image fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.InviteMember(ctx, "owner", space.ID, "viewer@example.test", RoleViewer); err != nil {
		t.Fatal(err)
	}
	if err := service.RespondInvitation(ctx, "viewer", space.ID, true); err != nil {
		t.Fatal(err)
	}
	pagePath, err := service.StoragePath(ctx, "viewer", space.ID, page.ID)
	if err != nil {
		t.Fatal(err)
	}
	filePath := path.Join(agentfs.WikiRoot, pagePath, attachmentDirectory, asset.ID)
	files := agentfs.Files{Store: service.Blobs, Account: "viewer", WorkspaceOptions: agentfs.WorkspaceOptions{Wiki: service}}
	source, err := files.ReadImageSource(ctx, filePath, 256)
	if err != nil || source.Name != asset.Name || !source.Sensitive || string(source.Data) != "image fixture" || source.Revision == "" {
		t.Fatalf("wiki attachment source: %+v, %v", source, err)
	}
	if err := service.RemoveMember(ctx, "owner", space.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if err := files.ValidateImageSource(ctx, source, 256); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("wiki source after revocation: %v", err)
	}
}

func TestWikiStorageUsesTheSameDocumentAsCollaboration(t *testing.T) {
	ctx := t.Context()
	service := wikiFixture(t, "", 0)
	space, err := service.CreateSpace(ctx, "owner", "\u8d44\u6599\u5e93", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: "\u539f\u59cb\u6807\u9898", Markdown: "\u539f\u59cb\u6b63\u6587"})
	if err != nil {
		t.Fatal(err)
	}
	name := pageDocumentPath(space.ID, page.ID)
	_, revision, err := service.StorageRead(ctx, "owner", name)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("---\ntype: Knowledge Page\ntitle: \u65b0\u6807\u9898\ntags: [\u6d41\u7a0b]\nx-clara-extra:\n  status: ready\n---\n# \u65b0\u6b63\u6587\n\n\u76f4\u63a5\u4fee\u6539\u6587\u4ef6\u3002\n")
	if err := service.StorageWrite(ctx, "owner", name, raw, false, true, revision, "plain-write"); err != nil {
		t.Fatal(err)
	}
	if err := service.StorageWrite(ctx, "owner", name, raw, false, true, revision, "plain-write"); err != nil {
		t.Fatalf("retry with the same operation: %v", err)
	}
	if err := service.StorageWrite(ctx, "owner", name, raw, false, true, revision, "stale-write"); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("stale file revision: %v", err)
	}
	current, err := service.GetPage(ctx, "owner", space.ID, page.ID)
	if err != nil || current.Title != "\u65b0\u6807\u9898" || !strings.Contains(current.Markdown, "\u76f4\u63a5\u4fee\u6539\u6587\u4ef6") || current.Revision <= page.Revision {
		t.Fatalf("file write and wiki projection diverged: %+v, %v", current, err)
	}
	if receipt, found, err := service.MutationReceipt(ctx, "owner", "plain-write"); err != nil || !found || receipt.PageID != page.ID {
		t.Fatalf("file edit receipt = %+v, %v, %v", receipt, found, err)
	}
	changes, err := service.Changes(ctx, "owner", space.ID, page.ID, page.Revision)
	if err != nil || len(changes) == 0 || changes[len(changes)-1].ToRevision != current.Revision {
		t.Fatalf("file write did not publish changes: %+v, %v", changes, err)
	}
	if _, err := service.SavePage(ctx, "owner", space.ID, page.ID, SavePageInput{
		BaseRevision: current.Revision, OperationID: "rpc-write", ClientID: "editor", Markdown: "Web \u5bcc\u6587\u672c\u7f16\u8f91",
	}); err != nil {
		t.Fatal(err)
	}
	updated, _, err := service.StorageRead(ctx, "owner", name)
	if err != nil || !strings.Contains(string(updated), "status: ready") || !strings.Contains(string(updated), "Web \u5bcc\u6587\u672c\u7f16\u8f91") {
		t.Fatalf("Web edit lost OKF fields: %q, %v", updated, err)
	}
	if _, err := service.StorageStat(ctx, "other", name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("another account can stat private file: %v", err)
	}
	search, err := service.StorageSearch(ctx, "owner", "/", "\u5bcc\u6587\u672c", "", 20)
	if err != nil || len(search.Hits) != 1 || search.Hits[0].Entry.Path != name {
		t.Fatalf("indexed file search = %+v, %v", search, err)
	}
}

func TestWikiStorageDirectoryAndAttachmentOperations(t *testing.T) {
	ctx := t.Context()
	service := wikiFixture(t, "", 0)
	const folder = "/manuals/pages/runbook/checklist"
	if err := service.StorageMkdir(ctx, "owner", folder, true); err != nil {
		t.Fatal(err)
	}
	found, err := service.StoragePath(ctx, "owner", "manuals", "checklist")
	if err != nil || found != folder {
		t.Fatalf("nested folder = %q, %v", found, err)
	}
	nodes, err := service.StorageList(ctx, "owner", "/manuals/pages")
	if err != nil || len(nodes) != 1 || nodes[0].Path != "/manuals/pages/runbook" || nodes[0].ID == "" {
		t.Fatalf("page directories = %+v, %v", nodes, err)
	}
	attachment := path.Join(folder, attachmentDirectory, "notes.txt")
	for range 2 {
		if err := service.StorageWrite(ctx, "owner", attachment, []byte("notes"), false, false, "", "write-notes"); err != nil {
			t.Fatal(err)
		}
	}
	raw, _, err := service.StorageRead(ctx, "owner", attachment)
	if err != nil || string(raw) != "notes" {
		t.Fatalf("attachment = %q, %v", raw, err)
	}
	if items, err := service.ListAttachments(ctx, "owner", "manuals", "checklist"); err != nil || len(items) != 1 || items[0].Name != "notes.txt" {
		t.Fatalf("Web attachment projection = %+v, %v", items, err)
	}
	if err := service.StorageRename(ctx, "owner", folder, "/manuals/pages/checklist"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.StorageRead(ctx, "owner", attachment); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("attachment remained readable on its old path: %v", err)
	}
	if _, _, err := service.StorageRead(ctx, "owner", "/manuals/pages/checklist/attachments/notes.txt"); err != nil {
		t.Fatalf("attached file lost after moving page: %v", err)
	}
}

func TestMigrateWikiStorageKeepsCurrentBodyAndReceipts(t *testing.T) {
	ctx := t.Context()
	service := wikiFixture(t, "", 0)
	if err := service.Blobs.WriteKnowledge(ctx, "owner", func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		if err := tx.WikiSpace.Create().SetID("legacy-space").SetOwnerID("owner").SetName("\u65e7\u8d44\u6599").
			SetDescription("").SetCreatedAt(1).SetUpdatedAt(1).Exec(ctx); err != nil {
			return err
		}
		if err := tx.WikiMember.Create().SetID("legacy-member").SetSpaceID("legacy-space").SetAccountID("editor").
			SetRole(RoleEditor).SetCreatedAt(1).SetJoinedAt(1).Exec(ctx); err != nil {
			return err
		}
		parsed, err := ParseEditorMarkdown("\u5f53\u524d\u6b63\u6587")
		if err != nil {
			return err
		}
		if err := tx.WikiPage.Create().SetID("legacy-page").SetSpaceID("legacy-space").SetTitle("\u65e7\u9875\u9762").SetDescription("").
			SetTags([]string{"\u65e7\u6807\u7b7e"}).SetDocument(parsed).SetRevision(1).SetCreatedAt(1).SetUpdatedAt(1).Exec(ctx); err != nil {
			return err
		}
		if err := tx.WikiRevision.Create().SetID("legacy-revision").SetPageID("legacy-page").SetAuthorID("owner").
			SetOperationID("old-edit").SetRequestHash("old-hash").SetClientID("old-client").
			SetBaseRevision(0).SetRevision(1).SetSteps([]json.RawMessage{}).SetCreatedAt(1).Exec(ctx); err != nil {
			return err
		}
		if err := tx.WikiComment.Create().SetID("legacy-comment").SetPageID("legacy-page").SetAuthorID("owner").SetAuthorName("owner").
			SetBody("\u65e7\u8bc4\u8bba").SetCreatedAt(1).Exec(ctx); err != nil {
			return err
		}
		if err := writer.Write(pageVersionPath("legacy-space", "legacy-page", 0), []byte("\u65e7\u6b63\u6587")); err != nil {
			return err
		}
		return writer.Write(pageVersionPath("legacy-space", "legacy-page", 1), []byte("\u5f53\u524d\u6b63\u6587"))
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := service.MigrateStorage(ctx); err != nil {
			t.Fatal(err)
		}
	}
	current, err := service.GetPage(ctx, "owner", "legacy-space", "legacy-page")
	if err != nil || current.Markdown != "\u5f53\u524d\u6b63\u6587" || current.Revision != 1 {
		t.Fatalf("migrated page = %+v, %v", current, err)
	}
	if _, err := service.Blobs.Scope(blob.Knowledge).Stat(ctx, "owner", pageVersionPath("legacy-space", "legacy-page", 0)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("historical bytes survived migration: %v", err)
	}
	if count, err := service.DB.WikiComment.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("comments after migration = %d, %v", count, err)
	}
	if receipt, found, err := service.FindPageSaveReceipt(ctx, "owner", "old-edit"); err != nil || !found || receipt.Revision != 1 {
		t.Fatalf("legacy receipt = %+v, %v, %v", receipt, found, err)
	}
	if members, err := service.ListMembers(ctx, "owner", "legacy-space"); err != nil || len(members) != 2 || members[1].Role != RoleEditor {
		t.Fatalf("legacy membership = %+v, %v", members, err)
	}
	if _, err := service.GetPage(ctx, "editor", "legacy-space", "legacy-page"); err != nil {
		t.Fatalf("migrated member lost access: %v", err)
	}
}
