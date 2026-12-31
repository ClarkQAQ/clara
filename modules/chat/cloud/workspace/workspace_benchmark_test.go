package workspace_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/agent/shell"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/core"
	"clara/pkg/model"
)

func BenchmarkWorkspaceSSHCopy(b *testing.B) {
	var connects atomic.Int32
	s, root, _ := agenttest.SetupAgentSSHWorkspace(b, func() { connects.Add(1) })
	for i := range 8 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("sample-%d", i)), []byte("data"), 0600); err != nil {
			b.Fatal(err)
		}
	}
	src := agentfs.Target{Scheme: "sftp", Alias: "fixture", Path: root}.String()
	item := s.Workspace.RunWorkspaceFiles(turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}, func() string { return agentfs.DefaultCwd }).Tools().Copy()
	connects.Store(0)
	for i := 0; b.Loop(); i++ {
		reply, err := item.Run(b.Context(), model.ToolCall{Input: fmt.Sprintf(`{"from":%q,"to":"local:///mnt/out-%d"}`, src, i)})
		if err != nil || reply.IsError {
			b.Fatalf("copy: %s %v", reply.Content, err)
		}
	}
	b.ReportMetric(float64(connects.Load())/float64(b.N), "connections/op")
}

func BenchmarkRemoteShell(b *testing.B) {
	s, root, _ := agenttest.SetupAgentSSHWorkspace(b, nil)
	const id = "ABCD-1234_abcd"
	dir, path := agenttest.DesktopDirectory(b, s, id)
	if err := os.WriteFile(filepath.Join(dir, "fixture-large.txt"), bytes.Repeat([]byte("x"), 1<<20), 0600); err != nil {
		b.Fatal(err)
	}
	command := "cat fixture-large.txt"
	if runtime.GOOS == "windows" {
		command = "type fixture-large.txt"
	}
	for _, host := range []agentfs.Target{
		{Scheme: "device", Alias: id, Path: path.String()},
		{Scheme: "sftp", Alias: "fixture", Path: filepath.ToSlash(root)},
	} {
		files := s.Workspace.RunWorkspaceFiles(turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}, host.String)
		item := shell.New(files)
		for _, sample := range []struct{ name, command string }{{"Short", "echo fixture"}, {"Large", command}} {
			b.Run(host.Scheme+"/"+sample.name, func(b *testing.B) {
				call := model.ToolCall{Name: "shell", Input: fmt.Sprintf(`{"command":%q}`, sample.command)}
				var start time.Time
				var first time.Duration
				var received int64
				ctx := core.WithToolOutput(b.Context(), func(offset int64, chunk string) error {
					if offset != received {
						b.Errorf("got offset %d, want %d", offset, received)
					}
					if received == 0 {
						first += time.Since(start)
					}
					received += int64(len(chunk))
					return nil
				})
				for b.Loop() {
					received = 0
					start = time.Now()
					result, err := item.Run(ctx, call)
					if err != nil || result.IsError || received == 0 || sample.name == "Large" && received != 1<<20 {
						b.Fatalf("received %d: %v, %s", received, err, result.Content[:min(120, len(result.Content))])
					}
				}
				b.ReportMetric(float64(first.Microseconds())/float64(b.N), "first-us/op")
				b.SetBytes(received)
			})
		}
	}
}
