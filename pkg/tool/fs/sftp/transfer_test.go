package sftp

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"clara/pkg/tool/fs"
	"github.com/pkg/sftp"
)

func TestRemoveBeyondTenThousandEntries(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "old")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10001; i++ {
		if err := os.WriteFile(filepath.Join(old, strconv.Itoa(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(root, filepath.Join(old, "alias")); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	left, right := net.Pipe()
	t.Cleanup(func() { _ = left.Close(); _ = right.Close() })
	server, err := sftp.NewServer(left, sftp.WithServerWorkingDirectory(root))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve() }()
	t.Cleanup(func() { _ = server.Close(); <-done })
	client, err := sftp.NewClientPipe(right, right)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	remote := FS{root: ".", client: client}
	if err := remote.RenameNoReplace(t.Context(), "/old/0", "/old/1"); err == nil {
		t.Fatal("overwrote an existing destination")
	}
	if err := remote.Remove(t.Context(), "/old", fs.RemoveOptions{Recursive: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tree still exists: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
}
