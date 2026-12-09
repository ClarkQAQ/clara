package blob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestReadHomeGreetingsRestoresMissingAndEmptyFile(t *testing.T) {
	store, _ := testLibrary(t, 0)
	files := store.Scope(HomeGreetings)
	ctx := t.Context()
	want := greetingLines(defaultHomeGreetings)
	restore := func(account string) {
		t.Helper()
		greetings, err := store.ReadHomeGreetings(ctx, account)
		if err != nil || len(greetings) != 6 || !slices.Equal(greetings, want) {
			t.Fatalf("restored greetings for %s = %q, %v", account, greetings, err)
		}
		body, err := files.Read(ctx, account, HomeGreetingsPath)
		if err != nil || !bytes.Equal(body, defaultHomeGreetings) {
			t.Fatalf("persisted greetings for %s = %q, %v", account, body, err)
		}
	}

	if err := files.Mkdir(ctx, "one", HomeGreetingsPath, 0755, false); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("greetings accepted a directory: %v", err)
	}
	restore("one")
	restore("two")
	if err := files.Write(ctx, "one", HomeGreetingsPath, []byte{0xff}, 0600, false, true); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("greetings accepted invalid UTF-8: %v", err)
	}
	if err := files.Write(ctx, "one", HomeGreetingsPath, []byte("  First  \r\n \nSecond\n"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if greetings, err := store.ReadHomeGreetings(ctx, "one"); err != nil || !slices.Equal(greetings, []string{"First", "Second"}) {
		t.Fatalf("custom greetings = %q, %v", greetings, err)
	}
	restore("two")
	if err := files.Remove(ctx, "one", HomeGreetingsPath, false); err != nil {
		t.Fatal(err)
	}
	if _, err := files.Stat(ctx, "one", HomeGreetingsPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted greetings still exist: %v", err)
	}
	restore("one")
	for _, body := range []string{"", " \t\r\n\u3000\n"} {
		if err := files.Write(ctx, "one", HomeGreetingsPath, []byte(body), 0600, false, true); err != nil {
			t.Fatal(err)
		}
		restore("one")
	}
}

func TestReadHomeGreetingsRepairsWithFullStorageQuota(t *testing.T) {
	store, _ := testLibrary(t, 1)
	store.initialLimits.MaxFileBytes = 1
	ctx := t.Context()
	if err := store.Write(ctx, "one", "/full", []byte("x"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if greetings, err := store.ReadHomeGreetings(ctx, "one"); err != nil || !slices.Equal(greetings, greetingLines(defaultHomeGreetings)) {
		t.Fatalf("default greetings with full quota = %q, %v", greetings, err)
	}
	if body, err := store.Scope(HomeGreetings).Read(ctx, "one", HomeGreetingsPath); err != nil || !bytes.Equal(body, defaultHomeGreetings) {
		t.Fatalf("persisted greetings with full quota = %q, %v", body, err)
	}
}

func TestReadHomeGreetingsPreservesConcurrentEdit(t *testing.T) {
	store, _ := testLibrary(t, 0)
	files := store.Scope(HomeGreetings)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := files.Write(ctx, "one", HomeGreetingsPath, []byte(" \n"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	revision, err := files.Revision(ctx, "one", HomeGreetingsPath)
	if err != nil {
		t.Fatal(err)
	}
	resume := make(chan struct{})
	resumeRead := sync.OnceFunc(func() { close(resume) })
	backend := &greetingReadGate{backend: store.backend, revision: revision, entered: make(chan struct{}), resume: resume}
	store.backend = backend
	var greetings []string
	var readErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		greetings, readErr = store.ReadHomeGreetings(ctx, "one")
	}()
	defer func() {
		resumeRead()
		<-done
	}()
	select {
	case <-backend.entered:
	case <-ctx.Done():
		t.Fatal("first read did not reach the old file")
	}
	if err := files.WriteIfMatch(ctx, "one", HomeGreetingsPath, []byte("Concurrent greeting\n"), 0600, false, revision); err != nil {
		t.Fatal(err)
	}
	resumeRead()
	<-done
	if readErr != nil || !slices.Equal(greetings, []string{"Concurrent greeting"}) {
		t.Fatalf("read after concurrent edit = %q, %v", greetings, readErr)
	}
}

type greetingReadGate struct {
	backend
	revision string
	entered  chan struct{}
	resume   <-chan struct{}
	once     sync.Once
}

func (b *greetingReadGate) open(ctx context.Context, key string) (io.ReadCloser, error) {
	if key == b.revision {
		b.once.Do(func() {
			close(b.entered)
			select {
			case <-b.resume:
			case <-ctx.Done():
			}
		})
	}
	return b.backend.open(ctx, key)
}
