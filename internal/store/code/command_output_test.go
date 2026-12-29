package code

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type countedOutput struct {
	io.ReaderAt
	bytes int
}

func (r *countedOutput) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.ReaderAt.ReadAt(p, off)
	r.bytes += n
	return n, err
}

func TestCommandOutputPageVerification(t *testing.T) {
	ctx := t.Context()
	s := New(t.TempDir(), Meta{})
	body := strings.Repeat("abcdefgh", 1<<17)
	ref, err := s.Put(ctx, body)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.home, "outputs", ref)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	reader := &countedOutput{ReaderAt: strings.NewReader(body)}
	for _, start := range []int{1, len(body)/2 - 1, len(body) - 7} {
		reader.bytes = 0
		text, err := readOutputBlocks(ctx, reader, info, ref, start, start+7)
		if err != nil || text != body[start:start+7] {
			t.Fatalf("page at %d: %q, %v", start, text, err)
		}
		if start == 1 && reader.bytes != len(body) || start != 1 && reader.bytes >= len(body) {
			t.Fatalf("page at %d read %d bytes", start, reader.bytes)
		}
	}
	// Preserve the identity, size and mtime. The requested block must still be checked.
	reader.ReaderAt = strings.NewReader(body[:len(body)-1] + "!")
	if _, err := readOutputBlocks(ctx, reader, info, ref, len(body)-1, len(body)); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Fatalf("changed block: %v", err)
	}
	if err := os.WriteFile(path, []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CommandOutputPage(ctx, s.home, ToolActivity{OutputRef: ref}, 0, 4); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Fatalf("truncated output: %v", err)
	}
}

func TestCommandOutputPageLog(t *testing.T) {
	ctx := t.Context()
	s := New(t.TempDir(), Meta{})
	a := ToolActivity{ID: "run:call", Name: "shell", Status: "running"}
	check := func(offset int, want string, size int) {
		t.Helper()
		text, total, err := CommandOutputPage(ctx, s.home, a, offset, 4)
		if err != nil || text != want || total != size {
			t.Fatalf("offset %d: %q of %d bytes, %v", offset, text, total, err)
		}
	}
	check(0, "", 0)
	if err := s.AppendCommandOutput(a.ID, 0, "xy界"); err != nil {
		t.Fatal(err)
	}
	check(0, "xy", 5)
	check(2, "界", 5)
	check(5, "", 5)
	if err := s.AppendCommandOutput(a.ID, 5, "🙂"); err != nil {
		t.Fatal(err)
	}
	a.Status, a.OutputBytes = "cancelled", 9
	check(5, "🙂", 9)
	if _, _, err := CommandOutputPage(ctx, s.home, a, 6, 4); !errors.Is(err, ErrOutputOffset) {
		t.Fatalf("split UTF-8: %v", err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, _, err := CommandOutputPage(cancelled, s.home, a, 0, 4); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled page: %v", err)
	}
	s.FinishCommandOutput(a.ID)
	if _, _, err := CommandOutputPage(ctx, s.home, a, 0, 4); err == nil {
		t.Fatal("missing interrupted log was treated as empty")
	}
}
