package agentfs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/file"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/sharefixture"
	corefs "clara/pkg/tool/fs"
)

func TestScanManyMarkdownFiles(t *testing.T) {
	ctx := t.Context()
	store, _, db := workspaceStoreWithDB(t)
	const count = 10003
	if err := store.Write(ctx, "one", "/notes/source.md", []byte("---\ntype: memory\n---\nneedle\n"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	digest, err := store.Revision(ctx, "one", "/notes/source.md")
	if err != nil {
		t.Fatal(err)
	}
	// Reuse a verified blob to isolate traversal cost from upload and indexing.
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		parent, err := tx.File.Query().Where(file.PathEQ([]byte("/notes"))).OnlyID(ctx)
		if err != nil {
			return err
		}
		for start := 1; start < count; start += 100 {
			var batch []*ent.FileCreate
			for i := start; i < min(start+100, count); i++ {
				name := fmt.Sprintf("/notes/note-%05d.md", i)
				batch = append(batch, tx.File.Create().SetAccountID("one").SetPath([]byte(name)).SetLibraryParentID(parent).SetMode(0600).SetModifiedAt(1).SetDigest(digest))
			}
			if err := tx.File.CreateBulk(batch...).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	files := Files{Store: store, Account: "one"}
	service := corefs.New(files)
	for _, test := range []struct {
		offset   int
		expected string
	}{
		{9999, "2 more entries. Continue with offset=10001"},
		{10001, "/mnt/notes/source.md\tfile\t"},
		{10003, "No further entries."},
	} {
		got := invoke(t, files.Tools().List(), map[string]any{"path": "/mnt/notes", "offset": test.offset, "limit": 2})
		if got.IsError || !strings.Contains(got.Content, test.expected) {
			t.Fatalf("list offset %d: %s", test.offset, got.Content)
		}
	}
	started := time.Now()
	glob, err := service.GlobDetailed(ctx, "/mnt/notes", corefs.GlobOptions{Pattern: "*.md", MaxResults: count})
	if err != nil || glob.Truncated || len(glob.Entries) != count {
		t.Fatalf("glob rows=%d err=%v warnings=%v", len(glob.Entries), err, glob.Warnings)
	}
	t.Logf("glob %d files: %s", count, time.Since(started))
	started = time.Now()
	seen := make(map[corefs.Path]bool)
	for _, offset := range []int{0, 9999} {
		page, err := service.GrepDetailed(ctx, "/mnt/notes", corefs.SearchOptions{Query: "needle", Include: []string{"**/*.md"}, MaxResults: 9999, Offset: offset})
		if err != nil || page.Skipped != 0 || page.Truncated != (offset == 0) {
			t.Fatalf("grep rows=%d err=%v warnings=%v", len(page.Hits), err, page.Warnings)
		}
		for i, hit := range page.Hits {
			if seen[hit.Path] || hit.Line < 4 || hit.Path != glob.Entries[offset+i].Path {
				t.Fatalf("inconsistent grep hit: %+v", hit)
			}
			seen[hit.Path] = true
		}
	}
	if len(seen) != count {
		t.Fatalf("incomplete grep: %d", len(seen))
	}
	t.Logf("grep %d files across two pages: %s", count, time.Since(started))
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	batches := 0
	_, err = files.ScanFiles(child, "/mnt/notes", func(batch []corefs.ScanFile) bool { batches++; cancel(); return true })
	if batches != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation after %d batches: %v", batches, err)
	}
}

func TestScanSharedDirectoryAndSyntheticRoot(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	if err := store.Write(ctx, "one", "/folder/a/note.md", []byte("marker"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/folder/b.txt", []byte("marker"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	folder, err := store.Stat(ctx, "one", "/folder")
	if err != nil {
		t.Fatal(err)
	}
	link := sharefixture.Create(t, ctx, store, "one", sharing.ShareTarget{EntryID: folder.ID}, blob.ShareViewer)
	sharefixture.Accept(t, ctx, store, "two", link)
	visitor := Files{Store: store, Account: "two"}
	root := SharedRoot + "/" + folder.ID
	got := invoke(t, visitor.Tools().List(), map[string]any{"path": root})
	if got.IsError || got.Content != root+"/a\tdir\t0\n"+root+"/b.txt\tfile\t6" {
		t.Fatalf("shared list = %s", got.Content)
	}
	result, err := corefs.New(visitor).GrepDetailed(ctx, "/", corefs.SearchOptions{Query: "marker", MaxResults: 1})
	if err != nil || !result.Truncated || len(result.Hits) != 1 || result.Hits[0].Path.String() != root+"/a/note.md" {
		t.Fatalf("shared scan = %+v, %v", result, err)
	}
	if err := store.RemoveMember(ctx, "one", folder.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if got := invoke(t, visitor.Tools().List(), map[string]any{"path": root}); !got.IsError {
		t.Fatalf("listed revoked share = %+v", got)
	}
}

func TestScanStreamsLongLinesAndSkipsBinary(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	line := strings.Repeat("x", 300<<10) + "needle"
	for name, body := range map[string]string{"note.md": line + "\n", "binary.bin": "\x00" + line} {
		if err := store.Write(ctx, "one", "/"+name, []byte(body), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	files := Files{Store: store, Account: "one"}
	page, err := corefs.New(files).GrepDetailed(ctx, "/mnt", corefs.SearchOptions{Query: "needle"})
	if err != nil || page.Truncated || page.Skipped != 1 || len(page.Hits) != 1 || page.Hits[0].Text != line || page.Hits[0].Path != "/mnt/note.md" {
		t.Fatalf("streamed grep rows=%d, err=%v warnings=%v", len(page.Hits), err, page.Warnings)
	}
}
