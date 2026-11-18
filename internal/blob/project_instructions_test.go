package blob

import (
	"errors"
	"io/fs"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/specialfile"
)

func TestProjectInstructionsDeletionSharesTheOuterTransaction(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	const project = "group-test"
	name := ProjectInstructionsFile(project)
	scope := store.Scope(ProjectInstructions)
	for _, account := range []string{"one", "two"} {
		if err := scope.Write(ctx, account, name, []byte(account), 0600, false, true); err != nil {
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
	if body, err := scope.Read(ctx, "two", name); err != nil || string(body) != "two" {
		t.Fatalf("another account's rules changed: %q %v", body, err)
	}
	if count, err := database.SpecialFile.Query().Where(specialfile.KindEQ(string(ProjectInstructions))).Count(ctx); err != nil || count != 1 {
		t.Fatalf("unexpected project instructions: %d %v", count, err)
	}
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		return DeleteProjectInstructions(ctx, tx, "one", "parent/child")
	}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("invalid project accepted: %v", err)
	}
}
