package knowledge

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"strings"
	"testing"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/testutil/postgresfixture"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/model"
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
	asset, err := service.UploadAttachment(ctx, "owner", space.ID, page.ID, "\u622a\u56fe.png", "", strings.NewReader("image fixture"))
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, service.Blobs, "owner", "viewer", blob.ShareTarget{SpaceID: space.ID}, RoleViewer)
	pagePath, err := service.StoragePath(ctx, "viewer", space.ID, page.ID)
	if err != nil {
		t.Fatal(err)
	}
	filePath := path.Join(agentfs.WikiRoot, pagePath, attachmentDirectory, asset.ID)
	files := agentfs.Files{Store: service.Blobs, Account: "viewer", WorkspaceOptions: agentfs.WorkspaceOptions{Wiki: service}}
	source, err := files.ReadFileSource(ctx, filePath, 256)
	if err != nil || source.Name != asset.Name || !source.Sensitive || string(source.Data) != "image fixture" || source.Revision == "" {
		t.Fatalf("wiki attachment source: %+v, %v", source, err)
	}
	if err := service.RemoveMember(ctx, "owner", space.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if err := files.ValidateFileSource(ctx, source, 256); !errors.Is(err, fs.ErrNotExist) {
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
	for _, query := range []string{"\u65b0\u6807\u9898", "\u6d41\u7a0b"} {
		search, err := service.StorageSearch(ctx, "owner", "/", query, "", 20)
		if err != nil || len(search.Hits) != 1 || search.Hits[0].Entry.Path != name || search.Hits[0].Snippet != "" {
			t.Fatalf("metadata search for %q = %+v, %v", query, search, err)
		}
	}
	for _, query := range []string{"\u539f\u59cb\u6807\u9898", "\u65b0\u6b63\u6587", "\u5bcc\u6587\u672c"} {
		search, err := service.StorageSearch(ctx, "owner", "/", query, "", 20)
		if err != nil || len(search.Hits) != 0 {
			t.Fatalf("obsolete title or body matched %q = %+v, %v", query, search, err)
		}
		catalog, err := service.Blobs.LibraryList(ctx, "owner", blob.LibraryFilter{Kind: "page", Query: query})
		if err != nil || len(catalog.Entries) != 0 {
			t.Fatalf("obsolete title or body in library for %q = %+v, %v", query, catalog, err)
		}
	}
	custom, err := service.Blobs.LibraryList(ctx, "owner", blob.LibraryFilter{Kind: "page", Query: "ready"})
	if err != nil || len(custom.Entries) != 1 || custom.Entries[0].PageID != page.ID {
		t.Fatalf("custom metadata after body edit: %+v, %v", custom, err)
	}
}

func TestWikiStorageSpaceSearch(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { verifyWikiStorageSpaceSearch(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verifyWikiStorageSpaceSearch(t, postgresfixture.DSN(t)) })
}

func verifyWikiStorageSpaceSearch(t *testing.T, databaseURL string) {
	ctx, s := t.Context(), wikiFixture(t, databaseURL, 0)
	create := func(title, description string) Space {
		t.Helper()
		space, err := s.CreateSpace(ctx, "owner", title, description)
		if err != nil {
			t.Fatal(err)
		}
		return space
	}
	first := create("项目手册", "参考资料")
	second := create("部门文档", "项目手册")
	sharefixture.Join(t, ctx, s.Blobs, "owner", "viewer", blob.ShareTarget{SpaceID: first.ID}, RoleViewer)
	seen := make(map[string]bool)
	var cursor string
	for i := range 2 {
		page, err := s.StorageSearchSpaces(ctx, "owner", "/", "项目手册", cursor, 1)
		if err != nil || len(page.Hits) != 1 || (page.NextCursor != "") != (i == 0) {
			t.Fatalf("search page %d: %+v, %v", i, page, err)
		}
		seen[page.Hits[0].Entry.Path] = true
		cursor = page.NextCursor
		if i == 0 {
			result, err := s.StorageSearchSpaces(ctx, "owner", path.Join("/", first.ID), "项目手册", cursor, 1)
			if !errors.Is(err, fs.ErrInvalid) || len(result.Hits) != 0 {
				t.Fatalf("cursor accepted with different root: %+v, %v", result, err)
			}
		}
	}
	if !seen[spaceDocumentPath(first.ID)] || !seen[spaceDocumentPath(second.ID)] {
		t.Fatalf("incomplete result: %v", seen)
	}
	for _, root := range []string{"/", path.Join("/", first.ID), spaceDocumentPath(first.ID)} {
		page, err := s.StorageSearchSpaces(ctx, "viewer", root, "项目手册", "", 1)
		if err != nil || len(page.Hits) != 1 || page.NextCursor != "" || page.Hits[0].Entry.Path != spaceDocumentPath(first.ID) || page.Hits[0].Entry.Meta["description"] != "参考资料" {
			t.Fatalf("viewer search under %q: %+v, %v", root, page, err)
		}
	}
	wikiPage, err := s.CreatePage(ctx, "owner", first.ID, CreatePageInput{Title: "项目手册页面", Description: "页面简介", Tags: []string{"共享"}})
	if err != nil {
		t.Fatal(err)
	}
	search := (agentfs.Files{Store: s.Blobs, Account: "viewer", WorkspaceOptions: agentfs.WorkspaceOptions{Wiki: s}}).Tools().Search()
	for _, tc := range []struct{ kind, path, description string }{
		{"space", spaceDocumentPath(first.ID), "参考资料"},
		{"page", pageDocumentPath(first.ID, wikiPage.ID), "页面简介"},
	} {
		input, err := json.Marshal(map[string]string{"kind": tc.kind, "path": agentfs.WikiRoot, "query": "项目手册"})
		if err != nil {
			t.Fatal(err)
		}
		result, err := search.Run(ctx, model.ToolCall{Name: "search", Input: string(input)})
		if err != nil || result.IsError {
			t.Fatalf("Agent %s search: %+v, %v", tc.kind, result, err)
		}
		var value struct {
			Hits []struct {
				Path        string
				Kind        string
				Description string
				EntryKind   string `json:"entry_kind"`
			}
		}
		wantPath := "local://" + path.Join(agentfs.WikiRoot, tc.path)
		if err := json.Unmarshal([]byte(result.Content), &value); err != nil || len(value.Hits) != 1 || value.Hits[0].Path != wantPath ||
			value.Hits[0].Kind != "file" || value.Hits[0].EntryKind != tc.kind || value.Hits[0].Description != tc.description {
			t.Fatalf("unexpected Agent %s search: %s, %v", tc.kind, result.Content, err)
		}
	}
	if err := s.RemoveMember(ctx, "owner", first.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if page, err := s.StorageSearchSpaces(ctx, "viewer", "/", "项目手册", "", 1); err != nil || len(page.Hits) != 0 {
		t.Fatalf("space searchable after access revoked: %+v, %v", page, err)
	}
}

func TestWikiStorageCreateReceipts(t *testing.T) {
	ctx := t.Context()
	s := wikiFixture(t, "", 0)
	folder, err := s.Blobs.CreateLibraryNode(ctx, "owner", "folder", "Project", "root")
	if err != nil {
		t.Fatal(err)
	}
	space, err := s.StorageCreate(ctx, "owner", "new-space", folder.ID, "", "项目手册", "")
	if err != nil || space.Kind != "space" || space.SpaceID == "" || space.PageID != "" {
		t.Fatalf("create space: %+v, %v", space, err)
	}
	if _, err := s.StorageCreate(ctx, "owner", "new-space", "root", "", "项目手册", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused receipt after changing folder: %v", err)
	}
	sharefixture.Join(t, ctx, s.Blobs, "owner", "editor", blob.ShareTarget{SpaceID: space.SpaceID}, RoleEditor)
	const body = "# 发布清单\n"
	page, err := s.StorageCreate(ctx, "editor", "new-page", "", space.SpaceID, "发布流程", body)
	if err != nil || page.Kind != "page" || page.SpaceID != space.SpaceID || page.PageID == "" {
		t.Fatalf("create page: %+v, %v", page, err)
	}
	if replay, err := s.StorageCreate(ctx, "editor", "new-page", "", space.SpaceID, "发布流程", body); err != nil || replay != page {
		t.Fatalf("replayed page: %+v, %v", replay, err)
	}
	if _, err := s.StorageCreate(ctx, "editor", "new-page", "", space.SpaceID, "发布流程", "changes"); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused receipt after changing content: %v", err)
	}
	if current, err := s.GetPage(ctx, "owner", space.SpaceID, page.PageID); err != nil || current.Markdown != body {
		t.Fatalf("page content: %+v, %v", current, err)
	}
	for _, tc := range []struct {
		actor, operation, parent, name string
		entry                          blob.LibraryEntry
	}{
		{"owner", "new-space", folder.ID, "项目手册", space},
		{"editor", "new-page", space.ID, "发布流程", page},
	} {
		receipt, found, err := s.MutationReceipt(ctx, tc.actor, tc.operation)
		if err != nil || !found || receipt.CreatedEntry() != tc.entry {
			t.Fatalf("receipt for %s: %+v, %v", tc.operation, receipt, err)
		}
		node, err := s.Blobs.LibraryEntry(ctx, "owner", tc.entry.ID)
		if err != nil || node.Kind != tc.entry.Kind || node.ParentID != tc.parent || node.Name != tc.name {
			t.Fatalf("library node for %s: %+v, %v", tc.operation, node, err)
		}
	}
}

func TestWikiStorageDirectoryAndAttachmentOperations(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { verifyWikiStorageDirectories(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verifyWikiStorageDirectories(t, postgresfixture.DSN(t)) })
}

func verifyWikiStorageDirectories(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	service := wikiFixture(t, databaseURL, 0)
	const folder = "/manuals/pages/checklist"
	if err := service.StorageMkdir(ctx, "owner", folder, true); err != nil {
		t.Fatal(err)
	}
	if err := service.StorageMkdir(ctx, "owner", "/manuals/pages/runbook", true); err != nil {
		t.Fatal(err)
	}
	spaces, err := service.StorageList(ctx, "owner", "/")
	if err != nil || len(spaces) != 1 || !blob.ValidFileID(spaces[0].ID) {
		t.Fatalf("space storage IDs = %+v, %v", spaces, err)
	}
	space, err := service.StorageStat(ctx, "owner", "/manuals")
	if err != nil || space.ID != spaces[0].ID {
		t.Fatalf("space storage stat = %+v, %v", space, err)
	}
	if err := service.DB.WikiPage.UpdateOneID("checklist").SetParentID("runbook").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	found, err := service.StoragePath(ctx, "owner", "manuals", "checklist")
	if err != nil || found != folder {
		t.Fatalf("legacy page canonical path = %q, %v", found, err)
	}
	nodes, err := service.StorageList(ctx, "owner", "/manuals/pages")
	if err != nil || len(nodes) != 2 || nodes[0].Path != folder || !blob.ValidFileID(nodes[0].ID) || nodes[1].Path != "/manuals/pages/runbook" || !blob.ValidFileID(nodes[1].ID) {
		t.Fatalf("page directories = %+v, %v", nodes, err)
	}
	if nodes, err := service.StorageList(ctx, "owner", "/manuals/pages/runbook"); err != nil || len(nodes) != 2 {
		t.Fatalf("page contains more than its body and attachments: %+v, %v", nodes, err)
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
	if err := service.StorageRename(ctx, "owner", folder, "/manuals/checklist"); err != nil {
		t.Fatal(err)
	}
	if err := service.StorageRename(ctx, "owner", folder, "/manuals/pages/runbook/checklist"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("moved a page into another page: %v", err)
	}
	if _, _, err := service.StorageRead(ctx, "owner", "/manuals/pages/runbook/checklist/attachments/notes.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old nested path is still readable: %v", err)
	}
	if raw, _, err := service.StorageRead(ctx, "owner", "/manuals/checklist/attachments/notes.txt"); err != nil || string(raw) != "notes" {
		t.Fatalf("single-level alias attachment = %q, %v", raw, err)
	}
	if err := service.StorageRemove(ctx, "owner", "/manuals", false); !errors.Is(err, blob.ErrDirectoryNotEmpty) {
		t.Fatalf("removed a nonempty space without recursion: %v", err)
	}
	if err := service.StorageMkdir(ctx, "owner", "/nested-mkdir/pages/ancestor/child", true); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("created a page inside another page: %v", err)
	}
	if err := service.StorageWrite(ctx, "owner", "/nested-write/pages/ancestor/child/page.md", []byte("unused"), true, false, "", "nested-write"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("write created a page inside another page: %v", err)
	}
	for _, id := range []string{"nested-mkdir", "nested-write"} {
		if _, err := service.GetSpace(ctx, "owner", id); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("rejected operation left space %q: %v", id, err)
		}
	}
	if count, err := service.DB.WikiPage.Query().Count(ctx); err != nil || count != 2 {
		t.Fatalf("rejected operations left extra pages: %d, %v", count, err)
	}
}
