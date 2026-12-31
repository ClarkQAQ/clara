package blob

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	ent "clara/ent/cloud"
	store "clara/internal/store/cloud"
)

func TestStorageReportsActualCommittedChanges(t *testing.T) {
	blobs, _ := testLibrary(t, 1<<20)
	ctx := t.Context()
	scope := blobs.Scope(Space)
	const path = "/heartbeat.txt"
	body := []byte("durable note")
	check := func(wantChanged bool, expected error, call func(context.Context) error) {
		t.Helper()
		tracked, changed := store.TrackCommittedChanges(ctx)
		if err := call(tracked); !errors.Is(err, expected) {
			t.Fatalf("operation error = %v, want %v", err, expected)
		}
		if changed.Load() != wantChanged {
			t.Fatalf("committed change = %t, want %t", changed.Load(), wantChanged)
		}
	}
	check(true, nil, func(ctx context.Context) error {
		return scope.Write(ctx, "one", path, body, 0644, false, false)
	})
	check(false, nil, func(ctx context.Context) error {
		return scope.Write(ctx, "one", path, body, 0644, false, true)
	})
	check(false, ErrVersionConflict, func(ctx context.Context) error {
		return scope.WriteIfMatch(ctx, "one", path, []byte("stale edit"), 0644, false, "bad revision")
	})
	check(false, nil, func(ctx context.Context) error {
		return scope.Rename(ctx, "one", path, path)
	})
	check(true, nil, func(ctx context.Context) error {
		return scope.SetMetadata(ctx, "one", path, nil, new(time.Unix(1000, 0)))
	})
	check(false, nil, func(ctx context.Context) error {
		return scope.SetMetadata(ctx, "one", path, nil, new(time.Unix(1000, 0)))
	})
	patch := map[string]any{"labels": map[string]any{"topic": "agent"}}
	check(true, nil, func(ctx context.Context) error {
		_, err := scope.PatchMeta(ctx, "one", path, patch, 0)
		return err
	})
	check(false, nil, func(ctx context.Context) error {
		_, err := scope.PatchMeta(ctx, "one", path, patch, 1)
		return err
	})
	check(true, nil, func(ctx context.Context) error {
		return scope.Remove(ctx, "one", path, false)
	})
	check(false, fs.ErrNotExist, func(ctx context.Context) error {
		return scope.Remove(ctx, "one", path, false)
	})
	rollback := errors.New("test rollback")
	check(false, rollback, func(ctx context.Context) error {
		return blobs.WriteKnowledge(ctx, "one", "one", func(_ *ent.Tx, writer *KnowledgeWriter) error {
			if err := writer.Write("/heartbeat.txt", body); err != nil {
				return err
			}
			return rollback
		})
	})
}
