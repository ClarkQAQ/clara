package fs_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/util/errs"
)

// Inject a write precisely between the final comparison and unlink, then
// exercise recovery through the open descriptor even after cancellation.
func TestUnlinkFileRecoversLastWrite(t *testing.T) {
	for _, phase := range []string{"unchanged", "before unlink", "after unlink", "occupied", "lost reply", "recovery failed"} {
		t.Run(phase, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			const name = "detached"
			writer, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			if _, err := writer.WriteString("old"); err != nil {
				t.Fatal(err)
			}
			file, err := root.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			item := fs.Removal{Mode: info.Mode(), Size: info.Size(), ModTime: info.ModTime(), Digest: sha256.Sum256([]byte("old"))}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var restored string
			err = item.UnlinkFile(ctx, file, func() error {
				if phase == "lost reply" {
					return fs.ErrOutcomeUnknown
				}
				if phase == "before unlink" {
					if _, err := writer.WriteAt([]byte("new"), 0); err != nil {
						return err
					}
					if err := root.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
						return err
					}
				}
				if err := root.Remove(name); err != nil {
					return err
				}
				cancel()
				if phase == "unchanged" || phase == "before unlink" {
					return nil
				}
				_, err := writer.WriteAt([]byte("new"), 0)
				return err
			}, func(reader io.Reader, alternate string) error {
				if phase == "occupied" && alternate == "" {
					return os.ErrExist
				}
				if phase == "recovery failed" {
					return io.ErrShortWrite
				}
				body, err := io.ReadAll(reader)
				restored = string(body)
				if phase == "occupied" && !strings.HasPrefix(alternate, ".clara-moved-") {
					t.Fatalf("invalid fallback path %q", alternate)
				}
				return err
			})
			switch phase {
			case "unchanged":
				if err != nil || restored != "" {
					t.Fatalf("unchanged source: %q, %v", restored, err)
				}
				if _, err := root.Stat(name); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("file left after successful cleanup: %v", err)
				}
			case "lost reply", "recovery failed":
				if !errors.Is(err, fs.ErrOutcomeUnknown) || restored != "" {
					t.Fatalf("unconfirmed removal: %q, %v", restored, err)
				}
			default:
				if !errs.IsCode(err, errs.CodeConflict) || restored != "new" {
					t.Fatalf("late write: %q, %v", restored, err)
				}
			}
		})
	}
}

type cleanupRace struct {
	*memory.FS
	beforeRemoval func(fs.Path, fs.Removal)
}

func (f cleanupRace) RemoveVerified(ctx context.Context, name fs.Path, expected fs.Removal) error {
	f.beforeRemoval(name, expected)
	return f.FS.RemoveVerified(ctx, name, expected)
}

func TestMoveNeverDeletesLateDirectoryEntries(t *testing.T) {
	for _, phase := range []string{"new child", "replacement", "changed detached file", "partial cleanup"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			storage := cleanupRace{FS: memory.New()}
			write := func(path fs.Path, data string) {
				t.Helper()
				if _, err := storage.WriteFile(ctx, path, []byte(data), fs.WriteOptions{Overwrite: true, CreateDirs: true}); err != nil {
					t.Fatal(err)
				}
			}
			write("/src/a", "aaa")
			write("/src/z", "zzz")
			var keep fs.Path
			files := 0
			storage.beforeRemoval = func(name fs.Path, expected fs.Removal) {
				if expected.IsDir {
					if phase == "new child" {
						keep = name + "/new"
						write(keep, "new")
					}
					return
				}
				files++
				switch {
				case phase == "replacement" && files == 1:
					keep = name.Dir() + "/z"
					write(keep, "new")
				case phase == "changed detached file" && files == 1, phase == "partial cleanup" && files == 2:
					write(name, "new")
					keep = name.Dir() + "/z"
					if files == 2 {
						keep = name.Dir() + "/a"
					}
				}
			}
			err := fs.TransferTree(ctx, storage, "/src", "/dst", fs.TransferOptions{Move: true}, true)
			if err == nil || keep == "" || !strings.Contains(err.Error(), "published") || !strings.Contains(err.Error(), keep.Dir().String()) {
				t.Fatalf("cleanup result: %v, expected retained entry %s", err, keep)
			}
			for name, want := range map[fs.Path]string{keep: "new", "/dst/a": "aaa", "/dst/z": "zzz"} {
				if body, err := storage.ReadFile(ctx, name, 0); err != nil || string(body) != want {
					t.Fatalf("read %s: %q, %v, want %q", name, body, err, want)
				}
			}
		})
	}
}
