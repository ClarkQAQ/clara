package transfer_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

func TestSSHTransferUsesOneConnectionPerEndpoint(t *testing.T) {
	var calls atomic.Int32
	s, root, _ := agenttest.SetupAgentSSHWorkspace(t, func() { calls.Add(1) })
	ctx := t.Context()
	files := agentfs.Files{Store: s.Blobs, Account: "one", Devices: s.Devices, Cwd: agentfs.DefaultCwd, RemoteAllowed: true}
	files.ShowHomeGreetings = true
	tools := files.Tools()
	remote := (&url.URL{Scheme: "sftp", Host: "fixture", Path: filepath.ToSlash(root)}).String()
	call := func(item tool.Tool, input map[string]any, fail bool) {
		t.Helper()
		payload, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		before := calls.Load()
		result, err := item.Run(ctx, model.ToolCall{Name: item.Info().Name, Input: string(payload)})
		if err != nil || result.IsError != fail {
			t.Fatalf("%s(%s) = %+v, %v", item.Info().Name, payload, result, err)
		}
		if opened := calls.Load() - before; opened != 1 {
			t.Fatalf("%s(%s) opened %d connections, want one", item.Info().Name, payload, opened)
		}
		if item.Info().Name == "move" && !fail {
			checkMoveStatus(t, input["from"].(string), input["to"].(string), result.Content)
		}
		checkTransferCleanup(t, s, root)
	}
	payload := bytes.Repeat([]byte("file data\x00"), 16384)
	for _, name := range []string{"a.dat", "nested/b.dat"} {
		if err := s.Blobs.Write(ctx, "one", "/src/"+name, payload, 0644, true, false); err != nil {
			t.Fatal(err)
		}
	}
	const src = "local:///mnt/src"
	call(tools.Mkdir(), map[string]any{"path": remote + "/old/empty", "parents": true}, false)
	call(tools.Mkdir(), map[string]any{"path": remote + "/old/empty"}, true)
	call(tools.Copy(), map[string]any{"from": src, "to": remote + "/old"}, true)
	call(tools.Copy(), map[string]any{"from": src, "to": remote + "/old", "overwrite": true}, false)
	if _, err := os.Stat(filepath.Join(root, "old/empty")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old directory was merged: %v", err)
	}
	call(tools.Move(), map[string]any{"from": remote + "/old", "to": remote + "/renamed"}, false)
	if _, err := os.Stat(filepath.Join(root, "old")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old directory still exists: %v", err)
	}
	call(tools.Move(), map[string]any{"from": remote + "/renamed", "to": "local:///mnt/import"}, false)
	if _, err := os.Stat(filepath.Join(root, "renamed")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("remote source not removed: %v", err)
	}
	call(tools.Move(), map[string]any{"from": src, "to": remote + "/export"}, false)
	if _, err := s.Blobs.Stat(ctx, "one", "/src"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("local source not removed: %v", err)
	}
	for _, name := range []string{"a.dat", "nested/b.dat"} {
		if body, err := os.ReadFile(filepath.Join(root, "export", name)); err != nil || !bytes.Equal(body, payload) {
			t.Fatalf("%s: remote size %d, %v", name, len(body), err)
		}
		if body, err := s.Blobs.Read(ctx, "one", "/import/"+name); err != nil || !bytes.Equal(body, payload) {
			t.Fatalf("%s: local size %d, %v", name, len(body), err)
		}
	}

	if err := os.WriteFile(filepath.Join(root, "greeting #1"), []byte("Hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dest := "local://" + agentfs.HomeGreetingsPath
	greeting := remote + "/greeting%20%231"
	call(tools.Move(), map[string]any{"from": greeting, "to": dest, "overwrite": true}, false)
	if body, err := files.ReadFile(ctx, corefs.Path(dest), 0); err != nil || string(body) != "Hello\n" {
		t.Fatalf("mounted file = %q, %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(root, "greeting #1")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("original name still in use: %v", err)
	}
	call(tools.Move(), map[string]any{"from": dest, "to": greeting}, false)
	if _, err := files.Stat(ctx, corefs.Path(dest)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("mounted file retained: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(root, "greeting #1")); err != nil || string(body) != "Hello\n" {
		t.Fatalf("exported file = %q, %v", body, err)
	}
}
