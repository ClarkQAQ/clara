package fs_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	clarafs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/local"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/tool/fs/mount"
	"clara/pkg/tool/fs/restricted"
	"clara/pkg/tool/fs/virtual"
	"clara/pkg/util/errs"
)

type instructionStreamFS struct{ *memory.FS }

func (instructionStreamFS) ReadFile(context.Context, clarafs.Path, int64) ([]byte, error) {
	return nil, errors.New("instructions must use the file stream")
}

func TestInstructionsFromReadsFullRules(t *testing.T) {
	ctx := t.Context()
	storage := instructionStreamFS{memory.New()}
	rootRules := strings.Repeat("root rule\n", 5000) + "root tail"
	nestedRules := strings.Repeat("目录规则\n", 5000) + "nested tail"
	for _, file := range []struct{ path, body string }{
		{"/project/AGENTS.md", rootRules},
		{"/project/nested/AGENTS.md", "overridden rules"},
		{"/project/nested/AGENTS.override.md", nestedRules},
		{"/project/nested/child.txt", "target"},
	} {
		if _, err := storage.WriteFile(ctx, clarafs.Path(file.path), []byte(file.body), clarafs.WriteOptions{CreateDirs: true}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := clarafs.InstructionsFrom(ctx, storage, "/project", "/project/nested/child.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := "/project/AGENTS.md\n" + rootRules + "\n\n/project/nested/AGENTS.override.md\n" + nestedRules
	if got != want {
		t.Fatalf("unexpected instructions of %d bytes (want %d)", len(got), len(want))
	}
}

func TestProvidersShareBehavior(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		storage, err := local.New(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		testProvider(t, storage, "/", true)
	})
	t.Run("memory", func(t *testing.T) {
		testProvider(t, memory.New(), "/", true)
	})
	t.Run("mount", func(t *testing.T) {
		base := memory.New()
		composite := mount.New()
		if err := composite.Mount("/workspace", base); err != nil {
			t.Fatal(err)
		}
		testProvider(t, composite, "/workspace", true)
	})
	t.Run("virtual", func(t *testing.T) {
		base := memory.New()
		ctx := context.Background()
		file := clarafs.Path("/docs/hello.txt")
		if _, err := base.WriteFile(ctx, file, []byte("hello\nworld\n"), clarafs.WriteOptions{
			Mode: 0o644, CreateDirs: true, Overwrite: true,
		}); err != nil {
			t.Fatal(err)
		}
		testProvider(t, virtual.New(base), "/", false)
	})
}

func testProvider(t *testing.T, storage clarafs.FS, root clarafs.Path, writable bool) {
	t.Helper()
	ctx := context.Background()
	file, err := clarafs.Join(root, "docs", "hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	if writable {
		if _, err := storage.WriteFile(ctx, file, []byte("hello\nworld\n"), clarafs.WriteOptions{
			Mode: 0o644, CreateDirs: true, Overwrite: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	entry, err := storage.Stat(ctx, file)
	if err != nil || entry.IsDir || entry.Size != 12 {
		t.Fatalf("stat = %+v, %v", entry, err)
	}
	data, err := storage.ReadFile(ctx, file, 1024)
	if err != nil || string(data) != "hello\nworld\n" {
		t.Fatalf("read = %q, %v", data, err)
	}
	offset, err := storage.ReadAt(ctx, file, 6, 5)
	if err != nil || string(offset) != "world" {
		t.Fatalf("readAt = %q, %v", offset, err)
	}
	for _, limit := range []int64{0, 64<<20 + 1} {
		body, err := storage.ReadFile(ctx, file, limit)
		if err != nil || string(body) != "hello\nworld\n" {
			t.Fatalf("read file with limit %d: %q, %v", limit, body, err)
		}
	}
	tail, err := storage.ReadAt(ctx, file, 6, 64<<20+1)
	if err != nil || string(tail) != "world\n" {
		t.Fatalf("large range: %q, %v", tail, err)
	}
	dir := file.Dir()
	entries, err := storage.ReadDir(ctx, dir)
	if err != nil || len(entries) != 1 || entries[0].Name != "hello.txt" {
		t.Fatalf("readDir = %+v, %v", entries, err)
	}
	service := clarafs.New(storage)
	hits, err := service.Grep(ctx, root, clarafs.SearchOptions{Query: "world"})
	if err != nil || len(hits) != 1 || hits[0].Line != 2 {
		t.Fatalf("grep = %+v, %v", hits, err)
	}
	if !writable {
		return
	}
	renamed, _ := clarafs.Join(root, "docs", "renamed.txt")
	if err := storage.Rename(ctx, file, renamed); err != nil {
		t.Fatal(err)
	}
	copied, _ := clarafs.Join(root, "copy.txt")
	if err := service.Copy(ctx, renamed, copied); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.ReadFile(ctx, copied, 1024); err != nil {
		t.Fatal(err)
	}
}

func TestWholeFileOperationsKeepTheTail(t *testing.T) {
	ctx := t.Context()
	storage := memory.New()
	service := clarafs.New(storage)
	nested := clarafs.Path(strings.Repeat("/dir", 65) + "/file")
	if _, err := service.Create(ctx, "/src"+nested, []byte(strings.Repeat("x", 16<<20)+"tail"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Replace(ctx, "/src"+nested, "tail", "last", false); err != nil {
		t.Fatal(err)
	}
	if walk, err := service.Walk(ctx, "/src", clarafs.WalkOptions{MaxDepth: 64}); err != nil || !walk.Truncated {
		t.Fatalf("explicit depth: %v, %v", walk.Truncated, err)
	}
	if err := service.Copy(ctx, "/src", "/dst"); err != nil {
		t.Fatal(err)
	}
	if data, err := storage.ReadAt(ctx, "/dst"+nested, 16<<20, 4); err != nil || string(data) != "last" {
		t.Fatalf("lost tail after replacement and copy: %q, %v", data, err)
	}
	body := make([]byte, 64<<20+1)
	body[len(body)-1] = 1
	if _, err := service.Create(ctx, "/large", body, 0); err != nil {
		t.Fatal(err)
	}
	if err := service.CopyFile(ctx, "/large", "/copy"); err != nil {
		t.Fatal(err)
	}
	if data, err := storage.ReadAt(ctx, "/copy", 64<<20, 1); err != nil || len(data) != 1 || data[0] != 1 {
		t.Fatalf("lost tail of large copy: %v, %v", data, err)
	}
}

func TestRestrictedPolicyBlocksWrites(t *testing.T) {
	base := memory.New()
	storage := restricted.New(base, restricted.Policy{Read: []string{"/public"}, Write: []string{"/public"}})
	ctx := context.Background()
	if _, err := storage.WriteFile(ctx, "/public/a.txt", []byte("a"), clarafs.WriteOptions{CreateDirs: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.WriteFile(ctx, "/private/a.txt", []byte("a"), clarafs.WriteOptions{CreateDirs: true}); !errs.IsCode(err, errs.CodeForbidden) {
		t.Fatalf("err = %v", err)
	}
}

func TestVirtualFilesystemRejectsWrites(t *testing.T) {
	base := memory.New()
	storage := virtual.New(base)
	_, err := storage.WriteFile(context.Background(), "/a.txt", []byte("x"), clarafs.WriteOptions{Overwrite: true})
	if !errs.IsCode(err, errs.CodeForbidden) {
		t.Fatalf("err = %v", err)
	}
}
