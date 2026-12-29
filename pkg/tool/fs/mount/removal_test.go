package mount_test

import (
	"crypto/sha256"
	"testing"

	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/tool/fs/mount"
	"clara/pkg/util/errs"
)

func TestRemoveVerifiedUsesLongestMount(t *testing.T) {
	ctx := t.Context()
	files := mount.New()
	outer, inner := memory.New(), memory.New()
	if err := files.Mount("/", outer); err != nil {
		t.Fatal(err)
	}
	if err := files.Mount("/nested", inner); err != nil {
		t.Fatal(err)
	}
	if _, err := outer.WriteFile(ctx, "/nested/item", []byte("keep"), fs.WriteOptions{CreateDirs: true}); err != nil {
		t.Fatal(err)
	}
	entry, err := files.WriteFile(ctx, "/nested/item", []byte("move"), fs.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expected := fs.Removal{Size: entry.Size, Mode: entry.Mode, ModTime: entry.ModTime}
	if err := fs.RemoveVerified(ctx, files, entry.Path, expected); !errs.IsCode(err, errs.CodeConflict) {
		t.Fatalf("removed unverified file: %v", err)
	}
	expected.Digest = sha256.Sum256([]byte("move"))
	if err := fs.RemoveVerified(ctx, files, entry.Path, expected); err != nil {
		t.Fatal(err)
	}
	if _, err := inner.Stat(ctx, "/item"); !errs.IsCode(err, errs.CodeNotFound) {
		t.Fatalf("inner file survived: %v", err)
	}
	if body, err := outer.ReadFile(ctx, "/nested/item", 0); err != nil || string(body) != "keep" {
		t.Fatalf("outer file changed: %q, %v", body, err)
	}
	if _, err := outer.WriteFile(ctx, "/item", []byte("move"), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fs.New(files).Transfer(ctx, "/item", "/nested/item", fs.TransferOptions{Move: true}); err != nil {
		t.Fatal(err)
	}
	if body, err := inner.ReadFile(ctx, "/item", 0); err != nil || string(body) != "move" {
		t.Fatalf("inner file: %q, %v", body, err)
	}
	if entries, err := outer.ReadDir(ctx, "/"); err != nil || len(entries) != 1 || entries[0].Name != "nested" {
		t.Fatalf("root mount leftovers: %v, %v", entries, err)
	}
}
