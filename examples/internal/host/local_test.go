package host

import (
	"bytes"
	"testing"

	"clara/pkg/core"
)

func TestFileStoreReadsEntireLargeCheckpoint(t *testing.T) {
	ctx := t.Context()
	store, err := FileStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Encoding this opaque journal crosses both the old Core and file read limits.
	state := core.State{ID: "large", Revision: 1, Script: bytes.Repeat([]byte("x"), 48<<20)}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(ctx, state.ID)
	if err != nil || !bytes.Equal(got.Script, state.Script) {
		t.Fatalf("read %d script bytes: %v", len(got.Script), err)
	}
	state.Script = nil
	state.Revision++
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
}
