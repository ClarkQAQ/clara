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
	skills := create("skill_pack", "Writing", docs.ID)
	stickers := create("sticker_pack", "Faces", "root")
	memory := create("memory", "Meetings", "root")
	if err := s.Scope(Index).Write(ctx, "one", memory.Path, []byte("---\ntitle: Planning review\ndescription: Quarterly briefing\ntags: [workflow]\n---\nSchedule notes"), 0600, false, true); err != nil {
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
	if err := s.Scope(StickerPacks).Write(ctx, "one", "/Faces/outline/wave.png", icon.Bytes(), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/Research/index.txt", "/index.txt", "/readme.pdf", "/photo.png", "/clip.mp4", "/voice.mp3", "/archive.zip"} {
		if err := s.Write(ctx, "one", name, []byte("sample"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, stickers.ID, ShareViewer))
	for _, tc := range []struct {
		name, account string
		filter        LibraryFilter
		want          []string
	}{
		{"top-level", "one", LibraryFilter{Category: "all", ParentID: "root"}, []string{"Research", "Faces", memory.Name, "index.txt", "readme.pdf", "photo.png", "clip.mp4", "voice.mp3", "archive.zip"}},
		{"skills", "one", LibraryFilter{Category: "skills", ParentID: "root"}, []string{"Writing"}},
		{"stickers", "two", LibraryFilter{Category: "stickers", Owner: "shared"}, []string{"Faces"}},
		{"memory", "one", LibraryFilter{Category: "memory"}, []string{memory.Name}},
		{"memory metadata", "one", LibraryFilter{Category: "memory", Query: "workflow"}, []string{memory.Name}},
		{"media", "one", LibraryFilter{Category: "media"}, []string{"photo.png", "clip.mp4", "voice.mp3"}},
		{"documents", "one", LibraryFilter{Category: "documents"}, []string{"index.txt", "index.txt", "readme.pdf"}},
		{"attachments", "one", LibraryFilter{AttachmentsOnly: true, View: "recommended"}, []string{"Research", "index.txt", "index.txt", "readme.pdf", "photo.png", "clip.mp4", "voice.mp3", "archive.zip", memory.Name, "wave.png"}},
		{"shared sticker attachment", "two", LibraryFilter{AttachmentsOnly: true, Query: "wave", Owner: "shared"}, []string{"wave.png"}},
		{"filtered folder", "one", LibraryFilter{Category: "documents", ParentID: docs.ID, Query: "index"}, []string{"index.txt"}},
		{"pack members", "one", LibraryFilter{ParentID: stickers.ID}, []string{"outline"}},
		{"legacy image filter", "one", LibraryFilter{Kind: "image"}, []string{"photo.png", "wave.png"}},
		{"all search includes pack members", "one", LibraryFilter{Category: "all", Query: "wave"}, []string{"wave.png"}},
		{"skill search includes manifest metadata", "one", LibraryFilter{Category: "skills", Query: "manuscript"}, []string{skill.Name}},
		{"sticker search includes shared members", "two", LibraryFilter{Category: "stickers", Owner: "shared", Query: "wave"}, []string{"wave.png"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := s.LibraryList(t.Context(), tc.account, tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range page.Entries {
				if entry.ID == memory.ID && (entry.Title != "Planning review" || entry.Path != memory.Path) {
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
	if err := s.LibraryMark(ctx, "one", docs.ID, nil); err != nil {
		t.Fatal(err)
	}
	favorite := true
	if err := s.LibraryMark(ctx, "one", memory.ID, &favorite); err != nil {
		t.Fatal(err)
	}
	recommended, err := s.LibraryList(ctx, "one", LibraryFilter{Category: "all", View: "recommended"})
	if err != nil || len(recommended.Entries) < 2 || recommended.Entries[0].ID != docs.ID || recommended.Entries[1].ID != memory.ID {
		t.Fatalf("recommended order: %+v, %v", recommended, err)
	}
}

func TestLibraryAttachmentSearchBeforePagination(t *testing.T) {
	s, db := testLibrary(t, 0)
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
	check(db.WikiSpace.Create().SetID("space").SetOwnerID("two").SetName("Report space").
		SetDescription("").SetCreatedAt(1).SetUpdatedAt(1).Exec(ctx))
	check(db.WikiPage.Create().SetID("page").SetSpaceID("space").SetTitle("Report page").
		SetDescription("").SetTags([]string{}).SetDocument([]byte("{}")).SetCreatedAt(1).SetUpdatedAt(1).Exec(ctx))
	wiki := s.Scope(Knowledge)
	check(wiki.Write(ctx, "two", "/space/pages/page/page.md", []byte("report"), 0600, true, false))
	check(wiki.Write(ctx, "two", "/space/pages/page/attachments/report.pdf", []byte("file"), 0600, true, false))
	_, err = s.CreateLibraryNode(ctx, "two", "skill_pack", "Report tools", "root")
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
	if len(general.Entries) != 5 {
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
	check(db.WikiPage.UpdateOneID("page").SetDeletedAt(2).Exec(ctx))
	checkSharedOnly("page")
	check(db.WikiPage.UpdateOneID("page").SetDeletedAt(0).Exec(ctx))
	check(db.WikiSpace.UpdateOneID("space").SetDeletedAt(2).Exec(ctx))
	checkSharedOnly("space")
}
