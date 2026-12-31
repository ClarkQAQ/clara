package node

import (
	"os"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/containers/cloud/spec"
	"clara/pkg/tool/shell"
	terminaltool "clara/pkg/tool/terminal"
	"github.com/ClarkQAQ/podkit/oci"
)

// Run with the Alpine minirootfs tar.gz paths from Podkit's test fixtures.
func TestGuestRestart(t *testing.T) {
	for platform, env := range map[string]string{"linux/arm64": "PODKIT_TEST_ROOTFS", "linux/amd64": "PODKIT_TEST_ROOTFS_AMD64"} {
		t.Run(platform, func(t *testing.T) {
			if os.Getenv(env) == "" {
				t.Skip("set " + env + " to a local Alpine rootfs")
			}
			f, err := os.Open(os.Getenv(env))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			w, err := New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			img, err := oci.Load(t.Context(), f, oci.Options{Home: w.home, Platform: platform})
			if err != nil {
				t.Fatal(err)
			}
			defer img.Close()
			for _, restart := range []string{"command", "container"} {
				t.Run(restart, func(t *testing.T) { runGuestRestart(t, w, img, restart) })
			}
		})
	}
}

func runGuestRestart(t *testing.T, w *Worker, img *oci.Image, restart string) {
	ctx := t.Context()
	p := spec.Policy{CPUs: 1, MemoryMiB: 128, DiskMiB: 32, Offline: true, Command: "custom", Exit: "restart", Restart: restart, MaxRetries: 1,
		Script: `printf '%070000d\n' 0; echo tail; sleep 300 & exit 7`}
	p.Normalize()
	c := &spec.Container{ID: restart, Grant: "active", Desired: "running", Policy: p, BindingVersion: 1, Revision: 1}
	call := func(q Request) Reply {
		t.Helper()
		q.ID, q.Binding, q.Revision = c.ID, 1, 1
		out, err := w.Call(ctx, q, nil)
		if err != nil {
			t.Fatal(q.Op, err)
		}
		return out
	}
	syncReq := Request{Op: "sync", Instance: c, Image: &spec.Image{Digest: img.Digest(), Platform: img.Platform()}, Node: &spec.Node{ID: "local"}}
	start := call(syncReq).Instance
	if start.Status != "running" {
		t.Fatal(start.Status, start.Error)
	}
	i := w.all()[c.ID]
	terminal := func(op, input string) *terminaltool.Frame {
		return call(Request{Op: "terminal", Terminal: &terminaltool.Request{ID: "pty", Op: op, Input: input, Cwd: "/"}}).Terminal
	}
	terminal("open", "")
	wait := func(done func() bool) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for !done() {
			if time.Now().After(deadline) {
				t.Fatal("guest did not reach expected state")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	wait(func() bool {
		i.mu.Lock()
		defer i.mu.Unlock()
		if i.timeRetry.IsZero() {
			return false
		}
		if u := i.c.Usage; u.Retry != 1 || u.ExitCode == nil || *u.ExitCode != 7 {
			t.Fatalf("first exit: %+v", u)
		}
		i.check(i.timeRetry)
		return true
	})
	wait(func() bool {
		i.mu.Lock()
		defer i.mu.Unlock()
		if i.c.Error != "startup_retry_limit" {
			return false
		}
		if u := i.c.Usage; u.ExitCode == nil || *u.ExitCode != 7 || u.Retry != 1 || !i.timeRetry.IsZero() {
			t.Fatalf("retry: %+v", u)
		}
		keep := restart == "command"
		if (i.c.RunID == start.RunID) != keep || (i.windows["pty"] != nil) != keep || i.vm.Usage().Tasks != len(i.windows) {
			t.Fatal("wrong restart scope or leaked child")
		}
		return true
	})
	if restart == "command" {
		terminal("send", "printf 'pty-%s\\n' alive\r")
		wait(func() bool { return strings.Contains(string(terminal("read", "").Output), "pty-alive") })
	}
	result := call(Request{Op: "shell", Shell: &shell.Spec{Command: `printf "%s" "$X"`, Env: map[string]string{"X": "ok"}}}).Shell
	if result.ExitCode != 0 || result.Output != "ok" {
		t.Fatal(result)
	}
	w.Disconnected()
	c.ManualStop = true
	if state := call(syncReq).Instance; state.Status != "stopped" {
		t.Fatal(state.Status)
	}
	var logs strings.Builder
	for {
		chunk := call(Request{Op: "logs", Offset: int64(logs.Len())})
		if len(chunk.Text) == 0 {
			break
		}
		logs.WriteString(chunk.Text)
		if chunk.Next != int64(logs.Len()) {
			t.Fatal("incorrect log cursor")
		}
	}
	if strings.Count(logs.String(), strings.Repeat("0", 70000)+"\ntail\n") != 2 || strings.Count(logs.String(), "exit 7") != 2 {
		t.Fatalf("missing or repeated output in %d bytes", logs.Len())
	}
}
