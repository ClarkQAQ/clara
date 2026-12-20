package blob

import (
	"errors"
	"io/fs"
	"testing"

	"clara/internal/db/ent"
)

func TestProjectInstructionsFollowFolder(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	const project = "group-test"
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		folder, err := store.CreateProjectFolder(ctx, tx, "one", "workspace")
		if err != nil {
			return err
		}
		return tx.SidebarGroup.Create().SetID(project).SetAccountID("one").SetTitle(project).SetWorkspaceFolderID(folder).SetPosition(0).Exec(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectInstructionsFile(ctx, database.Client, "two", project); !ent.IsNotFound(err) {
		t.Fatalf("foreign account resolved rules: %v", err)
	}
	name, err := ProjectInstructionsFile(ctx, database.Client, "one", project)
	if err != nil || name != "/workspace/AGENTS.md" {
		t.Fatalf("project instructions location: %q, %v", name, err)
	}
	if _, err := store.Stat(ctx, "one", name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unexpected virtual rules: %v", err)
	}
	if err := store.WriteIfMatch(ctx, "one", name, []byte("instructionsneedle"), 0600, false, EmptyRevision); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteIfMatch(ctx, "one", name, []byte("stale"), 0600, false, EmptyRevision); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale rules overwritten: %v", err)
	}
	roots := []SearchRoot{{Account: "one", Scope: Space, Path: "/workspace", Virtual: "/mnt/workspace"}}
	if page, err := store.SearchNodes(ctx, "one", roots, "instructionsneedle", "", 10); err != nil || len(page.Hits) != 0 {
		t.Fatalf("rules body indexed: %+v %v", page, err)
	}
	if page, err := store.SearchNodes(ctx, "one", roots, "AGENTS", "", 10); err != nil || len(page.Hits) != 1 {
		t.Fatalf("rules path missing: %+v %v", page, err)
	}
	if err := store.Rename(ctx, "one", "/workspace", "/renamed"); err != nil {
		t.Fatal(err)
	}
	moved, err := ProjectInstructionsFile(ctx, database.Client, "one", project)
	if err != nil || moved != "/renamed/AGENTS.md" {
		t.Fatalf("moved rules: %q %v", moved, err)
	}
	if err := database.SidebarGroup.DeleteOneID(project).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectInstructionsFile(ctx, database.Client, "one", project); !ent.IsNotFound(err) {
		t.Fatalf("deleted project resolved: %v", err)
	}
	if body, err := store.Read(ctx, "one", moved); err != nil || string(body) != "instructionsneedle" {
		t.Fatalf("rules lost: %q %v", body, err)
	}
}
