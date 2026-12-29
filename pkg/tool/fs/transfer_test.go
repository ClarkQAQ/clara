package fs_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/host"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/tool/fs/mount"
	"clara/pkg/util/errs"
)

func TestTransferReplacesWholeDirectory(t *testing.T) {
	for _, op := range []string{"copy", "move"} {
		t.Run(op, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			storage, err := host.New(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []fs.Path{"src/nested/new", "dst/old"} {
				if _, err := storage.WriteFile(ctx, name, []byte(name), fs.WriteOptions{CreateDirs: true}); err != nil {
					t.Fatal(err)
				}
			}
			service := fs.New(storage)
			opts := fs.TransferOptions{Move: op == "move"}
			if err := service.Transfer(ctx, "src", "dst", opts); !errs.IsCode(err, errs.CodeConflict) {
				t.Fatalf("default overwrite: %v", err)
			}
			opts.Overwrite = true
			for _, pair := range [][2]fs.Path{{"src", "dst/old"}, {"src", "src/nested"}, {"src/nested", "src"}} {
				if err := service.Transfer(ctx, pair[0], pair[1], opts); err == nil {
					t.Fatalf("accepted %s to %s", pair[0], pair[1])
				}
			}
			if err := service.Transfer(ctx, "src", "dst", opts); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "dst/old")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("merged destination: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(root, "dst/nested/new")); err != nil || string(data) != "src/nested/new" {
				t.Fatalf("copied file = %q, %v", data, err)
			}
			if _, err := os.Stat(filepath.Join(root, "src")); errors.Is(err, os.ErrNotExist) != opts.Move {
				t.Fatalf("source: %v", err)
			}
		})
	}
}

func TestTransferRejectsLinkTraversalAndMovesLinks(t *testing.T) {
	root := t.TempDir()
	storage, err := host.New(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := os.Mkdir(filepath.Join(root, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src", filepath.Join(root, "alias")); err != nil {
		t.Skip(err)
	}
	service := fs.New(storage)
	if err := service.Copy(ctx, "src", "alias/sub"); err == nil {
		t.Fatal("copied into source via alias")
	}
	if err := service.Copy(ctx, "alias", "dst"); err == nil {
		t.Fatal("copied link")
	}
	if err := service.Transfer(ctx, "alias", "moved", fs.TransferOptions{Move: true}); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(root, "moved")); err != nil || target != "src" {
		t.Fatalf("moved symlink %q, %v", target, err)
	}
}

type interruptedTransfer struct {
	fs.FS
	afterWrite func(fs.Path)
	publish    func() error
	mutations  int
}

func (f *interruptedTransfer) WriteStream(ctx context.Context, target fs.Path, r io.Reader, opts fs.WriteOptions) (fs.Entry, error) {
	f.mutations++
	out, err := fs.WriteStream(ctx, f.FS, target, r, opts)
	if err == nil && f.afterWrite != nil {
		f.afterWrite(target)
	}
	return out, err
}

func (f *interruptedTransfer) Rename(ctx context.Context, from, to fs.Path) error {
	f.mutations++
	if f.publish != nil && to == "/dst" && strings.Contains(from.String(), ".clara-transfer-") {
		if err := f.publish(); err != nil {
			return err
		}
	}
	return f.FS.Rename(ctx, from, to)
}

func (f *interruptedTransfer) RestoreTransfer(ctx context.Context, from, to fs.Path) error {
	f.mutations++
	return fs.RestoreTransfer(ctx, f.FS, from, to)
}

func (f *interruptedTransfer) Remove(ctx context.Context, name fs.Path, opts fs.RemoveOptions) error {
	f.mutations++
	return f.FS.Remove(ctx, name, opts)
}

func TestInterruptedCrossDeviceMove(t *testing.T) {
	for _, phase := range []string{"cancel", "source edit", "destination corruption", "publication failure", "lost confirmation", "cleanup edit", "late addition"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			storage := &interruptedTransfer{FS: memory.New()}
			write := func(name fs.Path, text string) {
				t.Helper()
				if _, err := storage.WriteFile(t.Context(), name, []byte(text), fs.WriteOptions{CreateDirs: true, Overwrite: true}); err != nil {
					t.Fatal(err)
				}
			}
			check := func(name fs.Path, want string) {
				t.Helper()
				if got, err := storage.ReadFile(t.Context(), name, 0); err != nil || string(got) != want {
					t.Fatalf("read %s=%q, %v, want %q", name, got, err, want)
				}
			}
			write("/src/a", "new")
			write("/dst/b", "old")
			switch phase {
			case "cancel":
				storage.afterWrite = func(fs.Path) { cancel() }
			case "source edit":
				storage.afterWrite = func(fs.Path) { write("/src/a", "alt") }
			case "destination corruption":
				storage.afterWrite = func(stage fs.Path) { write(stage, "bad") }
			case "publication failure":
				storage.publish = func() error { return errors.New("publication failed") }
			case "lost confirmation":
				storage.publish = func() error { return fs.ErrOutcomeUnknown }
			case "cleanup edit":
				storage.publish = func() error { write("/src/a", "alt"); return nil }
			case "late addition":
				storage.publish = func() error { write("/src/late", "kept"); return nil }
			}
			err := fs.TransferTree(ctx, storage, "/src", "/dst", fs.TransferOptions{Move: true, Overwrite: true}, true)
			if err == nil {
				t.Fatal("interrupted move reported success")
			}
			if phase == "lost confirmation" {
				if !errors.Is(err, fs.ErrOutcomeUnknown) || storage.mutations != 3 || !strings.Contains(err.Error(), ".clara-backup-") || !strings.Contains(err.Error(), ".clara-transfer-") {
					t.Fatalf("mutations=%d, error=%v", storage.mutations, err)
				}
				check("/src/a", "new")
				return
			}
			if phase == "late addition" || phase == "cleanup edit" {
				if !strings.Contains(err.Error(), "published") || !strings.Contains(err.Error(), "/src") {
					t.Fatalf("cleanup status: %v", err)
				}
				check("/dst/a", "new")
			} else {
				check("/dst/b", "old")
			}
			switch phase {
			case "cleanup edit", "source edit":
				check("/src/a", "alt")
			case "late addition":
				check("/src/late", "kept")
			default:
				check("/src/a", "new")
			}
			if entries, err := storage.ReadDir(t.Context(), "/"); err != nil || len(entries) != 2 {
				t.Fatalf("staging leftovers: %v, %v", entries, err)
			}
		})
	}
}

func TestMoveAcrossMounts(t *testing.T) {
	ctx := t.Context()
	files := mount.New()
	for _, prefix := range []fs.Path{"/left", "/right"} {
		if err := files.Mount(prefix, memory.New()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := files.WriteFile(ctx, "/left/dir/item", []byte("body"), fs.WriteOptions{CreateDirs: true}); err != nil {
		t.Fatal(err)
	}
	if err := fs.New(files).Transfer(ctx, "/left/dir", "/right/moved", fs.TransferOptions{Move: true}); err != nil {
		t.Fatal(err)
	}
	if data, err := files.ReadFile(ctx, "/right/moved/item", 0); err != nil || string(data) != "body" {
		t.Fatalf("moved data %q, %v", data, err)
	}
	if _, err := files.Stat(ctx, "/left/dir"); !errs.IsCode(err, errs.CodeNotFound) {
		t.Fatalf("source remains: %v", err)
	}
}

// Race the source rename itself, after the last verification of its public name.
type claimRace struct {
	*host.FS
	before func()
	after  func(fs.Path) error
}

func (f claimRace) RenameNoReplace(ctx context.Context, from, to fs.Path) error {
	if !strings.HasPrefix(to.Base(), ".clara-moved-") {
		return f.FS.RenameNoReplace(ctx, from, to)
	}
	if f.before != nil {
		f.before()
	}
	if err := f.FS.RenameNoReplace(ctx, from, to); err != nil {
		return err
	}
	return f.after(to)
}

func TestMoveSourceRenameRace(t *testing.T) {
	for _, change := range []string{"same metadata", "reoccupied", "lost reply", "cancel", "new writer", "open writer"} {
		t.Run(change, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir := t.TempDir()
			local, err := host.New(dir)
			if err != nil {
				t.Fatal(err)
			}
			src, _ := local.ResolvePath("src")
			dst, _ := local.ResolvePath("dst")
			write := func(name fs.Path, data string) {
				t.Helper()
				if err := os.WriteFile(filepath.FromSlash(string(name)), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(name fs.Path, expected string) {
				t.Helper()
				got, err := os.ReadFile(filepath.FromSlash(string(name)))
				if err != nil || string(got) != expected {
					t.Fatalf("read %s = %q, %v, want %q", name, got, err, expected)
				}
			}
			write(src, "old")
			before, err := local.Stat(ctx, src)
			if err != nil {
				t.Fatal(err)
			}
			var writer *os.File
			if change == "open writer" {
				writer, err = os.OpenFile(filepath.FromSlash(string(src)), os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer writer.Close()
			}
			var recovery fs.Path
			storage := claimRace{FS: local}
			storage.before = func() {
				if change == "same metadata" || change == "reoccupied" {
					write(src, "alt")
					if err := os.Chtimes(filepath.FromSlash(string(src)), before.ModTime, before.ModTime); err != nil {
						t.Fatal(err)
					}
				}
			}
			storage.after = func(path fs.Path) error {
				recovery = path
				switch change {
				case "new writer", "reoccupied":
					write(src, "new")
				case "open writer":
					_, err := writer.WriteAt([]byte("alt"), 0)
					return err
				case "lost reply":
					return fs.ErrOutcomeUnknown
				case "cancel":
					cancel()
				}
				return nil
			}
			opts := fs.TransferOptions{Move: true}
			err = fs.TransferTree(ctx, storage, src, dst, opts, true)
			check(dst, "old")
			if change == "open writer" {
				if runtime.GOOS == "windows" && err != nil && recovery == "" && strings.Contains(err.Error(), "published") {
					// Windows may refuse to rename a file opened without shared delete access.
					check(src, "old")
					return
				}
			}
			if err == nil || !strings.Contains(err.Error(), "published") || recovery == "" {
				t.Fatalf("unexpected move result: %v", err)
			}
			switch change {
			case "same metadata", "open writer":
				check(src, "alt")
			case "cancel":
				check(src, "old")
			case "new writer", "reoccupied", "lost reply":
				if !strings.Contains(err.Error(), recovery.String()) {
					t.Fatalf("missing recovery path: %v", err)
				}
				if change == "lost reply" {
					if !errors.Is(err, fs.ErrOutcomeUnknown) {
						t.Fatal(err)
					}
				} else {
					check(src, "new")
				}
				if change == "reoccupied" {
					check(recovery, "alt")
				} else {
					check(recovery, "old")
				}
			}
		})
	}
}

type caseFoldDirs struct{ *memory.FS }

func (f caseFoldDirs) Mkdir(ctx context.Context, p fs.Path, mode os.FileMode) error {
	if p.Base() == "A" {
		p = p.Dir() + "/a"
	}
	return fs.Mkdir(ctx, f.FS, p, mode)
}

func TestCrossEndpointDirectoryCollision(t *testing.T) {
	ctx := t.Context()
	files := mount.New()
	source, destination := memory.New(), memory.New()
	if err := files.Mount("/left", source); err != nil {
		t.Fatal(err)
	}
	if err := files.Mount("/right", caseFoldDirs{destination}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []fs.Path{"/src/A", "/src/a"} {
		if err := source.MkdirAll(ctx, dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, move := range []bool{false, true} {
		err := fs.New(files).Transfer(ctx, "/left/src", "/right/dst", fs.TransferOptions{Move: move})
		if !errs.IsCode(err, errs.CodeConflict) {
			t.Fatalf("move=%t merged directories: %v", move, err)
		}
		if entries, err := destination.ReadDir(ctx, "/"); err != nil || len(entries) != 0 {
			t.Fatalf("staging leftovers: %v, %v", entries, err)
		}
		if entries, err := source.ReadDir(ctx, "/src"); err != nil || len(entries) != 2 {
			t.Fatalf("source changed: %v, %v", entries, err)
		}
	}
}

func TestTransferOverlappingEndpointAliases(t *testing.T) {
	ctx := t.Context()
	files := mount.New()
	storage := memory.New()
	for _, name := range []fs.Path{"/first", "/second"} {
		if err := files.Mount(name, &struct{ fs.FS }{storage}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := storage.WriteFile(ctx, "/tree/child/file", []byte("kept"), fs.WriteOptions{CreateDirs: true}); err != nil {
		t.Fatal(err)
	}
	for _, move := range []bool{false, true} {
		for _, target := range []fs.Path{"/second/tree", "/second/tree/child", "/second/tree/child/nested"} {
			err := fs.New(files).Transfer(ctx, "/first/tree/child", target, fs.TransferOptions{Move: move, Overwrite: true})
			if err == nil {
				t.Fatalf("move=%t accepted overlap %s", move, target)
			}
			if data, err := storage.ReadFile(ctx, "/tree/child/file", 0); err != nil || string(data) != "kept" {
				t.Fatalf("source changed: %q, %v", data, err)
			}
		}
	}
}
