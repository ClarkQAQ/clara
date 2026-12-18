package blob

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
)

func TestProjectInstructionsDeletionSharesTheOuterTransaction(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	const project = "group-test"
	name := ProjectInstructionsFile(project)
	scope := store.Scope(ProjectInstructions)
	for account, id := range map[string]string{"one": project, "two": "other-project"} {
		if err := database.SidebarGroup.Create().SetID(id).SetAccountID(account).
			SetTitle(id).SetPosition(0).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := scope.Write(ctx, account, ProjectInstructionsFile(id), []byte(account), 0600, false, true); err != nil {
			t.Fatal(err)
		}
	}
	aborted := errors.New("abort")
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		if err := DeleteProjectInstructions(ctx, tx, "one", project); err != nil {
			return err
		}
		return aborted
	}); !errors.Is(err, aborted) {
		t.Fatalf("delete did not run: %v", err)
	}
	if body, err := scope.Read(ctx, "one", name); err != nil || string(body) != "one" {
		t.Fatalf("rules lost after rollback: %q %v", body, err)
	}
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		return DeleteProjectInstructions(ctx, tx, "one", project)
	}); err != nil {
		t.Fatal(err)
	}
	if body, err := scope.Read(ctx, "one", name); err != nil || len(body) != 0 {
		t.Fatalf("project did not return to its virtual empty rules: %q %v", body, err)
	}
	if body, err := scope.Read(ctx, "two", ProjectInstructionsFile("other-project")); err != nil || string(body) != "two" {
		t.Fatalf("another account's rules changed: %q %v", body, err)
	}
	if count, err := database.File.Query().Where(file.KindEQ(string(ProjectInstructions))).Count(ctx); err != nil || count != 1 {
		t.Fatalf("unexpected project instructions: %d %v", count, err)
	}
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		return DeleteProjectInstructions(ctx, tx, "one", "parent/child")
	}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("invalid project accepted: %v", err)
	}
}

func TestProjectInstructionsRequireOwnedProject(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	const id = "project"
	if err := database.SidebarGroup.Create().SetID(id).SetAccountID("one").SetTitle(id).SetPosition(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	name := ProjectInstructionsFile(id)
	scope := store.Scope(ProjectInstructions)
	if entry, err := scope.Stat(ctx, "one", name); err != nil || entry.Size != 0 || entry.Path != name {
		t.Fatalf("virtual rules stat: %+v, %v", entry, err)
	}
	if content, err := scope.DownloadMetadata(ctx, "one", name); err != nil || content.Revision != emptyDigest || !content.empty {
		t.Fatalf("virtual rules download: %+v, %v", content, err)
	}
	if body, revision, err := scope.ReadVersion(ctx, "one", name); err != nil || len(body) != 0 || revision != emptyDigest {
		t.Fatalf("virtual rules read: %q, %q, %v", body, revision, err)
	}
	if _, err := scope.Revision(ctx, "two", name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("foreign account resolved project rules: %v", err)
	}
	if err := scope.Write(ctx, "two", name, []byte("foreign"), 0600, false, true); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("foreign account wrote project rules: %v", err)
	}
	if err := scope.WriteIfMatch(ctx, "one", name, []byte("before deletion"), 0600, false, emptyDigest); err != nil {
		t.Fatal(err)
	}
	saved, err := scope.Revision(ctx, "one", name)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		if _, err := database.LockAccount(ctx, tx, "one"); err != nil {
			return err
		}
		if err := DeleteProjectInstructions(ctx, tx, "one", id); err != nil {
			return err
		}
		return tx.SidebarGroup.DeleteOneID(id).Exec(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.Read(ctx, "one", name); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("deleted rules read: %v", err)
	}
	if _, err := scope.Revision(ctx, "one", name); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("deleted rules revision: %v", err)
	}
	if _, err := scope.Stat(ctx, "one", name); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("deleted rules stat: %v", err)
	}
	if _, err := scope.DownloadMetadata(ctx, "one", name); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("deleted rules download: %v", err)
	}
	if _, err := scope.WriteStream(ctx, "one", name, strings.NewReader("late save"), 0600, false, true, saved); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("late save recreated rules: %v", err)
	}
	if count, err := database.File.Query().Where(file.KindEQ(string(ProjectInstructions))).Count(ctx); err != nil || count != 0 {
		t.Fatalf("unexpected rules after deletion: %d %v", count, err)
	}
}

func TestProjectInstructionsSearchSkipsLegacyOrphan(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	const id = "orphan"
	const query = "instructionsneedle"
	if err := database.SidebarGroup.Create().SetID(id).SetAccountID("one").SetTitle(id).SetPosition(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	name := ProjectInstructionsFile(id)
	scope := store.Scope(ProjectInstructions)
	if err := scope.Write(ctx, "one", name, []byte(query), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	roots := []SearchRoot{{Account: "one", Scope: ProjectInstructions, Path: name, Virtual: name}}
	if page, err := store.SearchNodes(ctx, "one", roots, query, "", 10); err != nil || len(page.Hits) != 0 {
		t.Fatalf("rule body was indexed: %+v, %v", page, err)
	}
	if page, err := store.SearchNodes(ctx, "one", roots, id, "", 10); err != nil || len(page.Hits) != 1 {
		t.Fatalf("owned rules search: %+v, %v", page, err)
	}
	if err := database.SidebarGroup.DeleteOneID(id).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if page, err := store.SearchNodes(ctx, "one", roots, id, "", 10); err != nil || len(page.Hits) != 0 {
		t.Fatalf("orphan visible in indexed search: %+v, %v", page, err)
	}
	if entries, err := scope.Search(ctx, "one", "/", id); err != nil || len(entries) != 0 {
		t.Fatalf("orphan visible in path search: %+v, %v", entries, err)
	}
}
