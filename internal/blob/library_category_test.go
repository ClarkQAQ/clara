package blob

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"slices"
	"testing"
)

func TestLibraryCategoryFilters(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	create := func(kind, name, parent string) LibraryEntry {
		t.Helper()
		node, err := s.CreateLibraryNode(ctx, "one", kind, name, parent)
		if err != nil {
			t.Fatal(err)
		}
		return node
	}
	docs := create("folder", "Research", "root")
	skills := create("folder", "Writing", docs.ID)
	images := create("folder", "Faces", "root")
	memory := create("memory", "Meetings", "root")
	if err := s.Write(ctx, "one", memory.Path, []byte("---\ntype: memory\ntitle: Meetings\ndescription: Quarterly briefing\ntags: [workflow]\n---\nSchedule notes"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	skill, err := s.CreateLibrarySkill(ctx, "one", skills.ID, "Proofreading")
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.GetLibrarySkill(ctx, "one", skill.ID)
	if err != nil {
		t.Fatal(err)
	}
	description := "Manuscript polish"
	if _, err := s.SaveLibrarySkill(ctx, "one", skill.ID, SkillEdit{Revision: current.Revision, Description: &description}); err != nil {
		t.Fatal(err)
	}
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	outline := create("folder", "outline", images.ID)
	if err := s.Write(ctx, "one", outline.Path+"/wave.png", icon.Bytes(), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/Research/index.txt", "/index.txt", "/readme.pdf", "/photo.png", "/clip.mp4", "/voice.mp3", "/archive.zip"} {
		if err := s.Write(ctx, "one", name, []byte("sample"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, images.ID, ShareViewer))
	for _, tc := range []struct {
		name, account string
		filter        LibraryFilter
		want          []string
	}{
		{"top-level", "one", LibraryFilter{Category: "all", ParentID: "root"}, []string{"Research", "Faces", memory.Name, "index.txt", "readme.pdf", "photo.png", "clip.mp4", "voice.mp3", "archive.zip"}},
		{"skills", "one", LibraryFilter{Category: "skills", ParentID: "root"}, []string{"Proofreading"}},
		{"folders", "one", LibraryFilter{Category: "folders", ParentID: "root"}, []string{"Research", "Writing", "Faces", "outline"}},
		{"subfolders", "one", LibraryFilter{Category: "folders", ParentID: docs.ID}, []string{"Writing"}},
		{"shared folders", "two", LibraryFilter{Category: "folders", Owner: "shared"}, []string{"Faces", "outline"}},
		{"folder search", "two", LibraryFilter{Category: "folders", Query: "outl"}, []string{"outline"}},
		{"images", "two", LibraryFilter{Kind: "image", Owner: "shared"}, []string{"wave.png"}},
		{"memory", "one", LibraryFilter{Category: "memory"}, []string{memory.Name}},
		{"memory metadata", "one", LibraryFilter{Category: "memory", Query: "workflow"}, []string{memory.Name}},
		{"media", "one", LibraryFilter{Category: "media"}, []string{"photo.png", "clip.mp4", "voice.mp3", "wave.png"}},
		{"documents", "one", LibraryFilter{Category: "documents"}, []string{"index.txt", "index.txt", "readme.pdf"}},
		{"attachments", "one", LibraryFilter{AttachmentsOnly: true, Owner: "mine"}, []string{"Faces", "Writing", "outline", "Research", "index.txt", "index.txt", "readme.pdf", "photo.png", "clip.mp4", "voice.mp3", "archive.zip", memory.Name, "wave.png"}},
		{"shared image attachment", "two", LibraryFilter{AttachmentsOnly: true, Query: "wave", Owner: "shared"}, []string{"wave.png"}},
		{"filtered folder", "one", LibraryFilter{Category: "documents", ParentID: docs.ID, Query: "index", Sort: "natural"}, []string{"index.txt"}},
		{"folder members", "one", LibraryFilter{ParentID: images.ID}, []string{"outline"}},
		{"legacy image filter", "one", LibraryFilter{Kind: "image"}, []string{"photo.png", "wave.png"}},
		{"all search includes folder members", "one", LibraryFilter{Category: "all", Query: "wave"}, []string{"wave.png"}},
		{"skill search includes manifest metadata", "one", LibraryFilter{Category: "skills", Query: "manuscript"}, []string{skill.Name}},
		{"image search includes shared members", "two", LibraryFilter{Kind: "image", Owner: "shared", Query: "wave"}, []string{"wave.png"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := s.LibraryList(t.Context(), tc.account, tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range page.Entries {
				if entry.ID == memory.ID && (entry.Title != "Meetings" || entry.Path != memory.Path) {
					t.Fatalf("memory display and path: %+v", entry)
				}
				names = append(names, entry.Name)
			}
			slices.Sort(names)
			slices.Sort(tc.want)
			if !slices.Equal(names, tc.want) {
				t.Fatalf("got %q, want %q", names, tc.want)
			}
		})
	}
	if _, err := s.LibraryList(ctx, "one", LibraryFilter{Category: "invalid"}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("invalid category: %v", err)
	}
	if err := s.Write(ctx, "one", skill.Path+"/scripts/tools/check", []byte("content"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{Category: "folders", Sort: "natural"}
	for i, want := range []string{"Faces", "outline", "Research", "Writing"} {
		page, err := s.LibraryListPage(ctx, "one", filter, 1)
		if err != nil || len(page.Entries) != 1 || page.Entries[0].Name != want || (page.NextCursor != "") != (i < 3) {
			t.Fatalf("folder page %d = %+v, %v", i, page, err)
		}
		filter.Cursor = page.NextCursor
	}
}

func TestLibraryAttachmentSearchBeforePagination(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.Write(ctx, "one", "/report.txt", []byte("shared"), 0600, false, false))
	shared, err := s.Stat(ctx, "one", "/report.txt")
	check(err)
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, shared.ID, ShareViewer))
	check(s.Write(ctx, "two", "/report.pdf", []byte("file"), 0600, false, false))
	_, err = s.CreateLibrarySkill(ctx, "two", "root", "Report tools")
	check(err)
	_, err = s.CreateLibrarySkill(ctx, "two", "root", "Report tools 2")
	check(err)

	filter := LibraryFilter{Query: "report", AttachmentsOnly: true}
	for i, want := range []string{"report.pdf", "report.txt"} {
		page, err := s.LibraryListPage(ctx, "two", filter, []int{1, 20}[i])
		check(err)
		if len(page.Entries) != 1 || page.Entries[0].Name != want || (page.NextCursor != "") != (i == 0) {
			t.Fatalf("attachment page %d = %+v, want %s", i+1, page, want)
		}
		filter.Cursor = page.NextCursor
	}
	for _, limit := range []int{-1, 51} {
		if _, err := s.LibraryListPage(ctx, "two", filter, limit); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("limit %d: %v", limit, err)
		}
	}
	general, err := s.LibraryList(ctx, "two", LibraryFilter{Query: "report"})
	check(err)
	if len(general.Entries) != 4 {
		t.Fatalf("ordinary search lost entries: %+v", general.Entries)
	}
	checkSharedOnly := func(deleted string) {
		t.Helper()
		page, err := s.LibraryList(ctx, "two", filter)
		check(err)
		if len(page.Entries) != 1 || page.Entries[0].ID != shared.ID {
			t.Fatalf("attachment search after deleting %s: %+v", deleted, page.Entries)
		}
	}
	check(s.Remove(ctx, "two", "/report.pdf", false))
	filter.Cursor = ""
	checkSharedOnly("file")
}
