package coding

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/model"
	sessiontool "clara/pkg/tool/session"
)

func sessionToolCall(t *testing.T, c *Conversation, op, key string, in sessiontool.Input) string {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range c.items {
		name := "clara__session__" + op
		if item.Info().Name != name {
			continue
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		out, err := item.Run(ctx, model.ToolCall{ID: key, Name: name, Input: string(raw)})
		if err != nil || out.IsError {
			t.Fatalf("%s(%s): %s, %v", name, raw, out.Content, err)
		}
		return out.Content
	}
	t.Fatal("missing session tool", op)
	return ""
}

func createTarget(t *testing.T, c *Conversation) session.SessionSummary {
	t.Helper()
	target := t.TempDir()
	raw := sessionToolCall(t, c, "make", "new", sessiontool.Input{Cwd: &target, Title: "target project"})
	var s session.SessionSummary
	if err := json.Unmarshal([]byte(raw), &s); err != nil || s.ID == "" {
		t.Fatal(raw, err)
	}
	cwd, err := filepath.EvalSymlinks(target)
	if err != nil || s.Cwd != cwd || s.Cwd == c.Workspace.Cwd {
		t.Fatalf("target workspace %s, %s", s.Cwd, cwd)
	}
	return s
}

func waitTarget(t *testing.T, c *Conversation, target, expected string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		s := sessionToolCall(t, c, "answer", "read", sessiontool.Input{ID: target})
		if strings.Contains(s, expected) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("missing final reply %q in %s", expected, s)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func TestSessionToolsOffline(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	target := createTarget(t, c)
	s := sessionToolCall(t, c, "list", "recent", sessiontool.Input{Query: "PROJECT"})
	if !strings.Contains(s, target.ID) {
		t.Fatal(s)
	}
	in := sessiontool.Input{ID: target.ID, Text: "unique offline request"}
	receipt := sessionToolCall(t, c, "send", "unique", in)
	if retried := sessionToolCall(t, c, "send", "unique", in); retried != receipt {
		t.Fatalf("different receipt: %s != %s", retried, receipt)
	}
	waitTarget(t, c, target.ID, "Demo response:")
	s = sessionToolCall(t, c, "answer", "attribution", sessiontool.Input{ID: target.ID})
	if !strings.Contains(s, `"source":"`+c.Store.Meta().ID+`"`) || !strings.Contains(s, `"request":"unique offline request"`) {
		t.Fatalf("answer attribution: %s", s)
	}
	s = sessionToolCall(t, c, "list", "find", sessiontool.Input{Query: "offline request"})
	if !strings.Contains(s, target.ID) {
		t.Fatalf("message search: %s", s)
	}
	s = sessionToolCall(t, c, "configure", "config", sessiontool.Input{ID: target.ID, ModelAlias: new("second")})
	if !strings.Contains(s, target.ID) {
		t.Fatal(s)
	}
	if view := sessionToolCall(t, c, "config", "current", sessiontool.Input{ID: target.ID}); !strings.Contains(view, "second") {
		t.Fatal(view)
	}
	if c.Store.Meta().Model != "fixture" {
		t.Fatal("changed sender model")
	}
	sessionToolCall(t, c, "archive", "archive", sessiontool.Input{ID: target.ID, Archived: new(true)})
	listed, err := session.List(c.Host.Config.Home, target.Project)
	if err != nil || len(listed) != 0 {
		t.Fatalf("archived target listed: %v, %v", listed, err)
	}
	archived := sessionToolCall(t, c, "list", "archive-list", sessiontool.Input{Archived: new(true)})
	if !strings.Contains(archived, target.ID) {
		t.Fatal(archived)
	}
	sessionToolCall(t, c, "archive", "restore", sessiontool.Input{ID: target.ID, Archived: new(false)})
	_, turns, _, err := session.HistoryPage(t.Context(), c.Host.Config.Home, target.ID, -1)
	if err != nil || len(turns) != 1 {
		t.Fatalf("%d turns after retry: %v", len(turns), err)
	}
	sessionToolCall(t, c, "remove", "delete", sessiontool.Input{ID: target.ID})
	if _, err := session.InspectSession(t.Context(), c.Host.Config.Home, target.ID); err == nil {
		t.Fatal("target not removed")
	}
}

func TestSessionToolsProcess(t *testing.T) {
	const key = "CLARA_TEST_SESSION_RECEIVER"
	if target := os.Getenv(key); target != "" {
		home := os.Getenv("CLARA_TEST_SESSION_HOME")
		meta, err := session.InspectSession(t.Context(), home, target)
		if err != nil {
			t.Fatal(err)
		}
		ws, err := ResolveWorkspace(meta.Cwd)
		if err != nil {
			t.Fatal(err)
		}
		store, err := session.Open(home, target, meta.Project)
		if err != nil {
			t.Fatal(err)
		}
		h := Host{Config: setting.Config{Home: home, DefaultModel: "fixture", Models: map[string]setting.Model{"fixture": {ID: "fixture"}}}, Models: func(context.Context, string) (model.LanguageModel, error) { return DemoModel{}, nil }}
		c, err := h.Open(t.Context(), ws, store, nil)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	target := createTarget(t, c)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSessionToolsProcess$")
	cmd.Env = append(os.Environ(), key+"="+target.ID, "CLARA_TEST_SESSION_HOME="+c.Host.Config.Home)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("child not ready: %q %v", line, err)
	}
	sessionToolCall(t, c, "send", "send", sessiontool.Input{ID: target.ID, Text: "from another process"})
	waitTarget(t, c, target.ID, "Demo response:")
	sessionToolCall(t, c, "send", "slow", sessiontool.Input{ID: target.ID, Text: "CANCEL_SLOW_TURN"})
	sessionToolCall(t, c, "send", "queued", sessiontool.Input{ID: target.ID, Text: "follow up"})
	if s := sessionToolCall(t, c, "queue", "pending", sessiontool.Input{ID: target.ID}); !strings.Contains(s, "follow up") {
		t.Fatal(s)
	}
	sessionToolCall(t, c, "stop", "stop", sessiontool.Input{ID: target.ID})
	s := sessionToolCall(t, c, "queue", "stopped", sessiontool.Input{ID: target.ID})
	var q appwire.InputQueue
	if err := json.Unmarshal([]byte(s), &q); err != nil || len(q.Returned) != 1 || !strings.Contains(s, "follow up") {
		t.Fatal(s, err)
	}
	if _, err := c.sessionTool(ctx, "queue", sessiontool.Input{ID: target.ID, QueueAction: "resume", QueueVersion: int64(q.Version) + 1}, "stale"); err == nil {
		t.Fatal("resumed a stale queue")
	}
	sessionToolCall(t, c, "queue", "resume", sessiontool.Input{ID: target.ID, QueueAction: "resume", QueueVersion: int64(q.Version)})
	waitTarget(t, c, target.ID, "follow up")
	if s := sessionToolCall(t, c, "queue", "after", sessiontool.Input{ID: target.ID}); strings.Contains(s, "follow up") {
		t.Fatal(s)
	}
}
