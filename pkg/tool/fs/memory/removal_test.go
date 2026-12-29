package memory_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/util/errs"
)

func TestRemoveVerifiedChecksMetadataAndDigest(t *testing.T) {
	ctx := t.Context()
	files := memory.New()
	entry, err := files.WriteFile(ctx, "/item", []byte("new"), fs.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expected := fs.Removal{Size: entry.Size, Mode: entry.Mode, ModTime: entry.ModTime, Digest: sha256.Sum256([]byte("new"))}
	changed := expected
	changed.Digest = sha256.Sum256([]byte("old"))
	permissions := expected
	permissions.Mode = 0600
	for _, stale := range []fs.Removal{changed, permissions} {
		if err := files.RemoveVerified(ctx, entry.Path, stale); !errs.IsCode(err, errs.CodeConflict) {
			t.Fatalf("accepted stale removal: %v", err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := files.RemoveVerified(cancelled, entry.Path, expected); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled removal: %v", err)
	}
	if body, err := files.ReadFile(ctx, entry.Path, 0); err != nil || string(body) != "new" {
		t.Fatalf("changed file: %q, %v", body, err)
	}
	if err := files.RemoveVerified(ctx, entry.Path, expected); err != nil {
		t.Fatal(err)
	}
	if _, err := files.Stat(ctx, entry.Path); !errs.IsCode(err, errs.CodeNotFound) {
		t.Fatalf("file survived removal: %v", err)
	}
}

func TestRemoveVerifiedRejectsNewChildren(t *testing.T) {
	ctx := t.Context()
	files := memory.New()
	if err := files.MkdirAll(ctx, "/tree", 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := files.Stat(ctx, "/tree")
	if err != nil {
		t.Fatal(err)
	}
	expected := fs.Removal{Mode: dir.Mode, IsDir: true}
	if _, err := files.WriteFile(ctx, "/tree/late", []byte("keep"), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := files.RemoveVerified(ctx, dir.Path, expected); !errs.IsCode(err, errs.CodeConflict) {
		t.Fatalf("accepted nonempty directory: %v", err)
	}
	if body, err := files.ReadFile(ctx, "/tree/late", 0); err != nil || string(body) != "keep" {
		t.Fatalf("late file: %q, %v", body, err)
	}
	if err := files.Remove(ctx, "/tree/late", fs.RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := files.RemoveVerified(ctx, dir.Path, expected); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveVerifiedRacesWithReplacement(t *testing.T) {
	ctx := t.Context()
	files := memory.New()
	entry, err := files.WriteFile(ctx, "/item", []byte("old"), fs.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expected := fs.Removal{Size: entry.Size, Mode: entry.Mode, ModTime: entry.ModTime, Digest: sha256.Sum256([]byte("old"))}
	done := make(chan error, 1)
	go func() {
		_, err := files.WriteFile(ctx, entry.Path, []byte("new"), fs.WriteOptions{Overwrite: true})
		done <- err
	}()
	err = files.RemoveVerified(ctx, entry.Path, expected)
	if writeErr := <-done; writeErr != nil {
		t.Fatal(writeErr)
	}
	if err != nil && !errs.IsCode(err, errs.CodeConflict) {
		t.Fatal(err)
	}
	if body, err := files.ReadFile(ctx, entry.Path, 0); err != nil || string(body) != "new" {
		t.Fatalf("replacement lost: %q, %v", body, err)
	}
}
