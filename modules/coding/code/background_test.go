package coding

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
	"clara/pkg/tool/terminal"
)

func sessionFixtureDB(t *testing.T, home string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, "sessions.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func testWindowHost(t *testing.T) (*Conversation, Host) {
	t.Helper()
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(name, t.TempDir())
	}
	c, h := testHost(t, t.TempDir(), DemoModel{})
	t.Cleanup(func() { _ = c.TerminalManager.Destroy(context.Background()) })
	finish(t, c, prompt.Execute, "Work in a shared terminal.")
	return c, h
}

type windowResult struct {
	Terminal, Output string
	Running          bool
	ExitCode         *int
}

func windowCall(t *testing.T, c *Conversation, action string) windowResult {
	t.Helper()
	body, err := c.TerminalManager.Action(t.Context(), "view/test", false, []byte(action))
	if err != nil {
		t.Fatal(err)
	}
	var result windowResult
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIdleTerminalCompletionPersistsWithoutRewritingTurn(t *testing.T) {
	c, h := testWindowHost(t)
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 1 {
		t.Fatalf("turns %v %v", turns, err)
	}
	db := sessionFixtureDB(t, h.Config.Home)
	readTranscript := func() []byte {
		t.Helper()
		var body []byte
		if err := db.QueryRowContext(t.Context(), "SELECT transcript FROM turns WHERE id = ?", turns[0].ID).Scan(&body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	before := readTranscript()
	windowCall(t, c, `{"op":"open","name":"build","command":"echo first","wait":"quiet"}`)
	end := windowCall(t, c, `{"op":"send","window":"build","text":"echo last\rexit 3\r","wait":"exit","timeout":3,"offset":0}`)
	if end.Running || end.ExitCode == nil || *end.ExitCode != 3 || !strings.Contains(end.Output, "first") || !strings.Contains(end.Output, "last") {
		t.Fatalf("terminal output: %+v", end)
	}
	if !bytes.Equal(before, readTranscript()) || c.Session.Active() != nil {
		t.Fatal("terminal output changed the conversation")
	}
	m := terminal.NewManager(terminal.Local(c.Workspace.Cwd), nil)
	defer m.Close()
	if err := m.Restore(c.Store.TerminalState()); err != nil {
		t.Fatal(err)
	}
	resumed := windowCall(t, &Conversation{TerminalManager: m}, `{"op":"read","window":"build","offset":0}`)
	if resumed.Output != end.Output || resumed.Terminal != end.Terminal {
		t.Fatal("lost persisted terminal output")
	}
}

func TestTerminalRecoveryReattachesOnlyInOriginalSession(t *testing.T) {
	c, h := testWindowHost(t)
	opened := windowCall(t, c, `{"op":"open","name":"diagnostic","command":"echo ready","wait":"quiet"}`)
	child, err := c.Store.Fork(t.Context(), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if len(child.TerminalState()) != 0 {
		t.Fatal("branch copied a live terminal")
	}
	id := c.Session.ID()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(h.Config.Home, id, c.Workspace.Root)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := h.Open(t.Context(), c.Workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	resumed := windowCall(t, reopened, `{"op":"send","window":"diagnostic","text":"echo resumed\r","wait":"quiet","offset":0}`)
	if !resumed.Running || resumed.Terminal != opened.Terminal || !strings.Contains(resumed.Output, "ready") || !strings.Contains(resumed.Output, "resumed") {
		t.Fatal(resumed)
	}
	windowCall(t, reopened, `{"op":"close","window":"diagnostic"}`)
	if reopened.TerminalManager.RunningWindows() != 0 || reopened.Session.Active() != nil {
		t.Fatal("window did not close independently")
	}
}

func TestCancelOnlyInterruptsTheWait(t *testing.T) {
	c, _ := testWindowHost(t)
	windowCall(t, c, `{"op":"open","name":"still-running","wait":"none"}`)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := c.TerminalManager.Action(ctx, "view/test", false, []byte(`{"op":"read","window":1,"wait":"exit","timeout":10}`))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled wait: %v", err)
	}
	if result := windowCall(t, c, `{"op":"read","window":1}`); !result.Running {
		t.Fatal("cancelled wait stopped the shell")
	}
}

func TestTaskTerminalsBelongToTheParentClaraSession(t *testing.T) {
	c, _ := testWindowHost(t)
	setup, err := c.buildTask(t.Context(), subagent.Spec{Name: "builder", Role: "general"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range setup.Tools {
		if item.Info().Name != "clara__terminal__open" {
			continue
		}
		result, err := item.Run(t.Context(), model.ToolCall{ID: "child-command", Input: `{"name":"child","command":"echo child-marker","wait":"quiet"}`})
		if err != nil || result.IsError {
			t.Fatal(result, err)
		}
	}
	if c.TerminalManager.RunningWindows() != 1 || c.Session.Active() != nil {
		t.Fatal("child terminal not shared with idle parent")
	}
	window := windowCall(t, c, `{"op":"read","window":"child","offset":0}`)
	if !strings.Contains(window.Output, "child-marker") {
		t.Fatalf("missing child output: %+v", window)
	}
}
