package deviceagent

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/tool"
	"clara/pkg/tool/fs/host"
)

func TestMain(m *testing.M) {
	if tool.RunTerminalHost() {
		return
	}
	os.Exit(m.Run())
}

func TestDesktopTerminalReconnect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("XDG_CACHE_HOME", root)
	var saved []byte
	manager := func() *tool.TerminalManager {
		files, err := host.New(root)
		if err != nil {
			t.Fatal(err)
		}
		backend := func(ctx context.Context, req tool.TerminalRequest) (tool.TerminalFrame, error) {
			var reply tool.TerminalFrame
			if req.Op == "detach" {
				return reply, nil
			}
			body, _ := json.Marshal(req)
			var data []byte
			method := "terminal"
			if req.Op == "read" {
				method = "terminal.read"
			}
			final, err := execute(ctx, files, appwire.DesktopRequest{Method: method, ID: 1, Data: body, OutputChunks: true}, func(part appwire.DesktopResponse) error {
				if part.Offset != int64(len(data)) || !part.More {
					t.Fatalf("invalid frame at %d", part.Offset)
				}
				data = append(data, part.Data...)
				return nil
			})
			if err != nil {
				return reply, err
			}
			if final.Offset != int64(len(data)) {
				t.Fatalf("final frame at %d", final.Offset)
			}
			err = json.Unmarshal(data, &reply)
			return reply, err
		}
		m := tool.NewTerminalManager(backend, func(data []byte) error { saved = data; return nil })
		if err = m.Restore(saved); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := manager()
	t.Cleanup(func() { _ = m.Destroy(context.Background()) })
	if _, err := m.Action(t.Context(), "user", false, []byte(`{"op":"open","cwd":".","command":"echo $$ > pid; export VALUE=hello"}`)); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = manager()
	out, err := m.Action(t.Context(), "other", false, []byte(`{"op":"send","window":1,"keys":["test $$ = $(cat pid) && echo now-$VALUE","Enter"],"match":"now-hello","timeout":3}`))
	if err != nil || !strings.Contains(string(out), `"waited":"match"`) {
		t.Fatalf("reconnected terminal: %s, %v", out, err)
	}
}
