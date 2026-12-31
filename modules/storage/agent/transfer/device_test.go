package transfer_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

func TestDesktopStreamBoundaries(t *testing.T) {
	s := agenttest.New(t)
	s.Devices = &device.Service{DB: s.DB}
	ctx := t.Context()
	const id = "ABCD-1234_abcd"
	dir, root := agenttest.DesktopDirectory(t, s, id)
	files, closeFiles, err := s.Devices.DesktopFiles(ctx, "one", id)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles()
	path := root + "/file"
	opt := corefs.WriteOptions{Mode: 0600, Overwrite: true}
	const chunk = appwire.DesktopChunkSize
	for _, size := range []int{0, chunk - 1, chunk, chunk + 1, 2*chunk + 3} {
		data := bytes.Repeat([]byte("ab"), size/2+1)[:size]
		entry, err := corefs.WriteStream(ctx, files, path, bytes.NewReader(data), opt)
		if err != nil || entry.Size != int64(size) {
			t.Fatalf("write %d bytes: %+v, %v", size, entry, err)
		}
		reader, err := files.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		offset := max(size-5, 0)
		if _, err := reader.(io.Seeker).Seek(int64(offset), io.SeekStart); err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(reader)
		if closeErr := reader.Close(); err != nil || closeErr != nil || !bytes.Equal(got, data[offset:]) {
			t.Fatalf("read tail of %d: %q, %v, %v", size, got, err, closeErr)
		}
	}
	broken := io.MultiReader(bytes.NewReader(make([]byte, chunk+1)), iotest.ErrReader(io.ErrUnexpectedEOF))
	if _, err := corefs.WriteStream(ctx, files, path, broken, opt); err == nil {
		t.Fatal("published interrupted upload")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "file")); err != nil || len(data) != 2*chunk+3 || data[0] != 'a' {
		t.Fatalf("changed previous file after interrupted upload: size %d, %v", len(data), err)
	}
	for i := range 513 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := files.ReadDir(ctx, root)
	if err != nil || len(entries) != 514 {
		t.Fatalf("listed %d files: %v", len(entries), err)
	}
	if err := corefs.RenameNoReplace(ctx, files, path, root+"/0"); err == nil {
		t.Fatal("replaced existing file")
	}
}

func checkTransferCleanup(t *testing.T, s *agent.Service, roots ...string) {
	t.Helper()
	for _, root := range roots {
		if err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.HasPrefix(entry.Name(), ".clara-") {
				return fmt.Errorf("left transfer artifact %q", name)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.Blobs.List(t.Context(), "one", "/")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Path, "/.clara-") {
			t.Fatalf("left Cloud transfer artifact %s", entry.Path)
		}
	}
}

func checkMoveStatus(t *testing.T, from, to, got string) {
	t.Helper()
	if want := "Moved " + from + " to " + to + "."; got != want {
		t.Fatalf("move status = %q, want %q", got, want)
	}
}

func TestMoveBetweenDesktopSSHAndCloud(t *testing.T) {
	s, sshRoot, _ := agenttest.SetupAgentSSHWorkspace(t, nil)
	ctx := t.Context()
	const first = "ABCD-1234_abcd"
	const second = "EFGH-5678_efgh"
	one, path1 := agenttest.DesktopDirectory(t, s, first)
	two, path2 := agenttest.DesktopDirectory(t, s, second)
	src := (&url.URL{Scheme: "device", Host: first, Path: path1.String() + "/source 目录"}).String()
	dst := (&url.URL{Scheme: "device", Host: second, Path: path2.String() + "/folder"}).String()
	ssh := (&url.URL{Scheme: "sftp", Host: "fixture", Path: filepath.ToSlash(sshRoot) + "/ssh"}).String()
	files := s.Workspace.RunWorkspaceFiles(turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}, func() string { return agentfs.DefaultCwd })
	tools := files.Tools()
	call := func(item tool.Tool, from, to string, overwrite, conflict bool) {
		t.Helper()
		extra := ""
		if overwrite {
			extra = `,"overwrite":true`
		}
		input := fmt.Sprintf(`{"from":%q,"to":%q%s}`, from, to, extra)
		result, err := item.Run(ctx, model.ToolCall{Name: item.Info().Name, Input: input})
		if err != nil || result.IsError != conflict {
			t.Fatalf("%s(%s) = %+v, %v", item.Info().Name, input, result, err)
		}
		if item.Info().Name == "move" && !conflict {
			checkMoveStatus(t, from, to, result.Content)
		}
		checkTransferCleanup(t, s, one, two, sshRoot)
	}
	for _, dir := range []string{filepath.Join(one, "source 目录", "empty"), filepath.Join(two, "folder", "obsolete")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	data := append(bytes.Repeat([]byte("test\x00bytes"), 16384), "last bytes"...)
	if err := os.WriteFile(filepath.Join(one, "source 目录", "file #1"), data, 0600); err != nil {
		t.Fatal(err)
	}
	call(tools.Copy(), src, dst, false, true)
	call(tools.Move(), src, dst, false, true)
	if _, err := os.Stat(filepath.Join(two, "folder", "obsolete")); err != nil {
		t.Fatal(err)
	}
	call(tools.Copy(), src, dst, true, false)
	if _, err := os.Stat(filepath.Join(two, "folder", "obsolete")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old tree merged: %v", err)
	}
	const cloud = "local:///mnt/import"
	const child = "/file%20%231"
	moveRoute := func(directory bool, route ...string) {
		t.Helper()
		for i, from := range route[:len(route)-1] {
			to := route[i+1]
			call(tools.Move(), from, to, directory && i == 0, false)
			if _, err := files.Stat(ctx, corefs.Path(from)); !errs.IsCode(err, errs.CodeNotFound) {
				t.Fatalf("source %s still present or inaccessible: %v", from, err)
			}
			name := to
			if directory {
				if entries, err := files.ReadDir(ctx, corefs.Path(to)); err != nil || len(entries) != 2 {
					t.Fatalf("incomplete tree %s: %v, %v", to, entries, err)
				}
				if entries, err := files.ReadDir(ctx, corefs.Path(to+"/empty")); err != nil || len(entries) != 0 {
					t.Fatalf("empty directory under %s: %v, %v", to, entries, err)
				}
				name += child
			}
			if body, err := files.ReadFile(ctx, corefs.Path(name), 0); err != nil || !bytes.Equal(body, data) {
				t.Fatalf("destination %s: got %d bytes, %v", name, len(body), err)
			}
		}
	}
	moveRoute(true, src, dst, ssh, src, cloud, dst)
	moveRoute(false, dst+child, src, ssh, cloud, dst+child)
}

func TestCrossEndpointMoveDetectsOpenWriter(t *testing.T) {
	s, sshRoot, _ := agenttest.SetupAgentSSHWorkspace(t, nil)
	const id = "ABCD-1234_abcd"
	desktopRoot, desktopPath := agenttest.DesktopDirectory(t, s, id)
	files := s.Workspace.RunWorkspaceFiles(turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}, func() string { return agentfs.DefaultCwd })
	for _, endpoint := range []struct{ scheme, alias, root, path string }{
		{"device", id, desktopRoot, desktopPath.String()},
		{"sftp", "fixture", sshRoot, filepath.ToSlash(sshRoot)},
	} {
		t.Run(endpoint.scheme, func(t *testing.T) {
			ctx := t.Context()
			root := (&url.URL{Scheme: endpoint.scheme, Host: endpoint.alias, Path: endpoint.path}).String()
			name := filepath.Join(endpoint.root, "source")
			if err := os.WriteFile(name, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			writer, err := os.OpenFile(name, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			before, err := writer.Stat()
			if err != nil {
				t.Fatal(err)
			}
			// The source has already been read and checked. Change its bytes
			// through the existing descriptor without changing size or mtime.
			injected := false
			opts := corefs.TransferOptions{Move: true, CheckSource: func() error {
				if _, err := writer.WriteAt([]byte("new"), 0); err != nil {
					return err
				}
				if err := writer.Sync(); err != nil {
					return err
				}
				if err := os.Chtimes(name, before.ModTime(), before.ModTime()); err != nil {
					return err
				}
				injected = true
				return nil
			}}
			dest := "/writer-" + endpoint.scheme
			err = corefs.New(files).Transfer(ctx, corefs.Path(root+"/source"), corefs.Path(agentfs.DefaultCwd+dest), opts)
			if !injected || err == nil || !strings.Contains(err.Error(), "published") {
				t.Fatalf("injected=%v, move error=%v", injected, err)
			}
			if body, err := s.Blobs.Read(ctx, "one", dest); err != nil || string(body) != "old" {
				t.Fatalf("published bytes %q, %v", body, err)
			}
			if _, statErr := os.Stat(name); errors.Is(statErr, fs.ErrNotExist) {
				matches, globErr := filepath.Glob(filepath.Join(endpoint.root, ".clara-moved-*"))
				if globErr != nil || len(matches) != 1 || !strings.Contains(err.Error(), root+"/"+filepath.Base(matches[0])) {
					t.Fatalf("missing recovery path: %v, %v, %v", err, matches, globErr)
				}
				name = matches[0]
			}
			if body, err := os.ReadFile(name); err != nil || string(body) != "new" {
				t.Fatalf("lost edit at %s: %q, %v", name, body, err)
			}
		})
	}
}
