package knowledge

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"clara/internal/blob"
	"clara/internal/testutil/postgresfixture"
	"clara/internal/testutil/sharefixture"
)

func TestLibrarySpacesCategory(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkLibrarySpacesCategory(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkLibrarySpacesCategory(t, postgresfixture.DSN(t)) })
}

func checkLibrarySpacesCategory(t *testing.T, dsn string) {
	s := wikiFixture(t, dsn, 1<<20)
	ctx := t.Context()
	folder, err := s.Blobs.CreateLibraryNode(ctx, "owner", "folder", "Handbooks", "root")
	if err != nil {
		t.Fatal(err)
	}
	folderID, err := blob.ResolveFileID(ctx, s.DB.Client, folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := s.CreateSpace(blob.WithLibraryLocation(ctx, folderID), "owner", "Engineering Handbook", "")
	if err != nil {
		t.Fatal(err)
	}
	private, err := s.CreateSpace(ctx, "owner", "Operations", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePage(ctx, "owner", shared.ID, CreatePageInput{Title: "Handbook checklist"}); err != nil {
		t.Fatal(err)
	}
	check := func(actor string, filter blob.LibraryFilter, want ...string) {
		t.Helper()
		filter.ParentID, filter.Category = "root", "spaces"
		page, err := s.Blobs.LibraryList(ctx, actor, filter)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, item := range page.Entries {
			if item.Kind != "space" {
				t.Fatalf("unexpected entry in spaces category: %+v", item)
			}
			got = append(got, item.SpaceID)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("spaces category for %s with %+v: got %v, want %v", actor, filter, got, want)
		}
	}
	check("owner", blob.LibraryFilter{}, shared.ID, private.ID)
	check("owner", blob.LibraryFilter{Query: "Handbook", Source: "created"}, shared.ID)
	check("owner", blob.LibraryFilter{Source: "uploaded"})
	link := sharefixture.Create(t, ctx, s.Blobs, "owner", blob.ShareTarget{SpaceID: shared.ID}, RoleViewer)
	check("viewer", blob.LibraryFilter{})
	sharefixture.Accept(t, ctx, s.Blobs, "viewer", link)
	check("viewer", blob.LibraryFilter{Owner: "shared", Query: "Handbook"}, shared.ID)
	check("viewer", blob.LibraryFilter{}, shared.ID)
	check("other", blob.LibraryFilter{Query: "Handbook"})
}

func TestLibraryKnowledgeNodes(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkLibraryKnowledge(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkLibraryKnowledge(t, postgresfixture.DSN(t)) })
}
func checkLibraryKnowledge(t *testing.T, dsn string) {
	s := wikiFixture(t, dsn, 1<<20)
	ctx := t.Context()
	folder, err := s.Blobs.CreateLibraryNode(ctx, "owner", "folder", "project", "root")
	if err != nil {
		t.Fatal(err)
	}
	fid, err := blob.ResolveFileID(ctx, s.DB.Client, folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	space, err := s.CreateSpace(blob.WithLibraryLocation(ctx, fid), "owner", "Engineering", "")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := s.Blobs.LocateLibraryEntry(ctx, "owner", blob.LibraryLocator{SpaceID: space.ID})
	if err != nil || parent.ParentID != folder.ID || parent.Name != space.Name {
		t.Fatalf("%+v %v", parent, err)
	}
	p, err := s.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: "Report"})
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Blobs.LocateLibraryEntry(ctx, "owner", blob.LibraryLocator{SpaceID: space.ID, PageID: p.ID})
	if err != nil || page.ParentID != parent.ID {
		t.Fatalf("%+v %v", page, err)
	}
	if _, err := s.StoragePatchMeta(ctx, "owner", path.Join("/", space.ID), map[string]any{"title": "Engineering Handbook"}, space.MetadataRevision); err != nil {
		t.Fatal(err)
	}
	listed, err := s.Blobs.LibraryList(ctx, "owner", blob.LibraryFilter{Category: "all", Query: "Engineering Handbook"})
	if err != nil || len(listed.Entries) != 1 || listed.Entries[0].ID != parent.ID || listed.Entries[0].Name != "Engineering Handbook" {
		t.Fatalf("renamed space: %+v, %v", listed, err)
	}
	section, err := s.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: "Section"})
	if err != nil {
		t.Fatal(err)
	}
	sectionEntry, err := s.Blobs.LocateLibraryEntry(ctx, "owner", blob.LibraryLocator{SpaceID: space.ID, PageID: section.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.StorageRename(ctx, "owner", pageRootPath(space.ID, p.ID), path.Join(pageRootPath(space.ID, section.ID), p.ID)); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("move under a page: %v", err)
	}
	if err := s.DB.WikiPage.UpdateOneID(p.ID).SetParentID(section.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	pageNodeID, err := blob.ResolveFileID(ctx, s.DB.Client, page.ID)
	if err != nil {
		t.Fatal(err)
	}
	sectionNodeID, err := blob.ResolveFileID(ctx, s.DB.Client, sectionEntry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.File.UpdateOneID(pageNodeID).SetLibraryParentID(sectionNodeID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Blobs.BackfillLibraryCatalog(ctx); err != nil {
			t.Fatal(err)
		}
	}
	projected, err := s.Blobs.LibraryEntry(ctx, "owner", page.ID)
	if err != nil || projected.ParentID != parent.ID || projected.Path != page.Path {
		t.Fatalf("flattened page: %+v, %v", projected, err)
	}
	legacy, err := s.DB.WikiPage.Get(ctx, p.ID)
	if err != nil || legacy.ParentID != section.ID {
		t.Fatalf("legacy parent metadata: %+v, %v", legacy, err)
	}
	if err := s.Blobs.LibraryActions(ctx, "owner", &sectionEntry); err != nil || sectionEntry.CanMove || !sectionEntry.CanRename || !sectionEntry.CanDelete {
		t.Fatalf("legacy parent page actions: %+v, %v", sectionEntry, err)
	}
	if listed, err := s.Blobs.LibraryList(ctx, "owner", blob.LibraryFilter{ParentID: parent.ID, Category: "documents"}); err != nil ||
		len(listed.Entries) != 2 || !slices.ContainsFunc(listed.Entries, func(entry blob.LibraryEntry) bool { return entry.ID == page.ID }) {
		t.Fatalf("flattened pages in category: %+v, %v", listed, err)
	}
	if listed, err := s.Blobs.LibraryList(ctx, "owner", blob.LibraryFilter{ParentID: sectionEntry.ID, Category: "documents"}); err != nil ||
		len(listed.Entries) != 0 {
		t.Fatalf("legacy parent page entries: %+v, %v", listed, err)
	}
	f, err := s.UploadAttachment(ctx, "owner", space.ID, p.ID, "notes.txt", "", strings.NewReader("Summary"))
	if err != nil {
		t.Fatal(err)
	}
	attachment, err := s.Blobs.LocateLibraryEntry(ctx, "owner", blob.LibraryLocator{SpaceID: space.ID, PageID: p.ID, AttachmentID: f.ID})
	if err != nil || attachment.ParentID != page.ID || attachment.Kind != "text" || !attachment.CanEditContent || attachment.ShareTargetID != space.ID {
		t.Fatalf("%+v %v", attachment, err)
	}
	content, err := s.Blobs.LibraryContent(ctx, "owner", attachment.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{RoleEditor, RoleViewer} {
		link := sharefixture.Create(t, ctx, s.Blobs, "owner", blob.ShareTarget{SpaceID: space.ID}, role)
		sharefixture.Accept(t, ctx, s.Blobs, role, link)
		shared, err := s.Blobs.LibraryEntry(ctx, role, parent.ID)
		if err != nil || shared.Role != role || shared.CanEditContent {
			t.Fatalf("shared space: %+v %v", shared, err)
		}
		shared, err = s.Blobs.LibraryEntry(ctx, role, attachment.ID)
		if err != nil || shared.Role != role || shared.CanEditContent != (role == RoleEditor) {
			t.Fatalf("shared attachment: %+v %v", shared, err)
		}
		if role == RoleViewer {
			_, err = s.Blobs.WriteLibraryContent(ctx, role, attachment.ID, content.Revision, strings.NewReader("forbidden"))
			if !errors.Is(err, fs.ErrPermission) {
				t.Fatal(err)
			}
		}
	}
	revision, err := s.Blobs.WriteLibraryContent(ctx, RoleEditor, attachment.ID, content.Revision, strings.NewReader("Edited"))
	if err != nil {
		t.Fatal(err)
	}
	f, latest, err := s.GetAttachment(ctx, "owner", space.ID, p.ID, f.ID)
	if err != nil || latest.Revision != revision || f.Size != 6 {
		t.Fatalf("%+v %+v %v", f, latest, err)
	}
	if err = s.Blobs.RemoveLibraryNode(ctx, "owner", folder.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blobs.LibraryEntry(ctx, "owner", attachment.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	trashed, err := s.Blobs.ListTrash(ctx, "owner", "", 10)
	if err != nil || len(trashed) != 1 {
		t.Fatalf("%+v %v", trashed, err)
	}
	if err := s.Blobs.RestoreTrash(ctx, "owner", trashed[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blobs.LibraryEntry(ctx, "owner", attachment.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Blobs.RemoveLibraryNode(ctx, "owner", folder.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Blobs.ClearTrash(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if count, err := s.DB.WikiSpace.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("%d %v", count, err)
	}
}
