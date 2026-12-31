package blob

import (
	"errors"
	"io/fs"
	"testing"

	"clara/ent/cloud/file"
)

func TestScopeForActor(t *testing.T) {
	ctx := t.Context()
	files, db := testLibrary(t, 128)
	scopePolicies["sample"] = func(path string) error {
		if path == "/" || path == "/file" {
			return nil
		}
		return fs.ErrPermission
	}
	defer delete(scopePolicies, "sample")
	scope := files.ScopeFor("sample", "two")
	if err := scope.Write(ctx, "one", "/file", []byte("scoped"), 0600, true, true); err != nil {
		t.Fatal(err)
	}
	row := db.File.Query().Where(file.NamespaceEQ("sample")).OnlyX(ctx)
	if row.CreatorID != "two" || row.AccountID != "one" {
		t.Fatalf("unexpected actor or owner: %+v", row)
	}
	if _, err := files.Read(ctx, "one", "/file"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("visible in personal library: %v", err)
	}
	if err := scope.Write(ctx, "one", "/file", make([]byte, 129), 0600, true, true); !errors.Is(err, ErrQuota) {
		t.Fatalf("expected quota rejection: %v", err)
	}
	if b, err := scope.Read(ctx, "one", "/file"); err != nil || string(b) != "scoped" {
		t.Fatalf("failed write changed data: %q, %v", b, err)
	}
}
