package code

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
)

func TestListAllProjectSessions(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	db, err := openDatabase(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, err = openFixtureDatabase(t, home).ExecContext(ctx, `
		WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<65537)
		INSERT INTO sessions(id,project,cwd,updated_key,metadata,checkpoint)
		SELECT printf('session_%05d',i),'/project','/project','',
			CAST(printf('{"ID":"session_%05d"}',i) AS BLOB),x'7b7d' FROM seq`)
	if err != nil {
		t.Fatal(err)
	}
	items, err := List(home, "/project")
	if err != nil || len(items) != 65537 || items[0].ID != "session_00001" || items[len(items)-1].ID != "session_65537" {
		t.Fatalf("listed %d sessions: %v", len(items), err)
	}
}

func TestLargeSessionReopensAndRewindsWithAllWorkerSnapshots(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	meta := Meta{Project: "/project", Cwd: "/project", FirstPrompt: strings.Repeat("a", 64<<10) + "end"}
	store := New(home, meta)
	defer store.Close()

	// Three base64-encoded worker snapshots alone occupy 60 MiB.
	payload := bytes.Repeat([]byte("w"), 15<<20)
	workers := map[string][]byte{"one": payload, "two": payload, "three": payload}
	previous := model.NewUserMessage("previous")
	previous.Metadata = &model.MessageMetadata{Subagents: workers}
	state := core.State{ID: "session_large", Messages: []model.Message{previous}}
	saveArchiveState(t, store, &state)
	state.ActiveRun = "run_large"
	state.Messages = append(state.Messages, model.NewUserMessage("continue"))
	saveArchiveState(t, store, &state)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	items, err := List(home, meta.Project)
	if err != nil || len(items) != 1 || items[0].FirstPrompt != meta.FirstPrompt {
		t.Fatalf("lost large metadata: %v", err)
	}
	reopened, err := Open(home, state.ID, meta.Project)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	check := func(s *Store, count int) {
		t.Helper()
		loaded, err := s.Load(ctx, s.Meta().ID)
		if err != nil || len(loaded.Messages) != count || loaded.Messages[0].Metadata == nil {
			t.Fatalf("got %d messages: %v", len(loaded.Messages), err)
		}
		for id, raw := range workers {
			if !bytes.Equal(loaded.Messages[0].Metadata.Subagents[id], raw) {
				t.Fatalf("lost worker %s", id)
			}
		}
	}
	check(reopened, 2)
	state.ActiveRun, state.Messages = "", nil
	saveArchiveState(t, reopened, &state)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := reopened.Fork(cancelled, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled rewind returned %v", err)
	}
	child, err := reopened.Fork(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	check(child, 1)
}

func TestLargeTurnKeepsLateInputAndTail(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	s := New(home, Meta{Project: "/project"})
	defer s.Close()
	prompt := strings.Repeat("p", 256<<10) + "尾"
	state := core.State{ID: "session_turn", ActiveRun: "run_turn", Messages: []model.Message{model.NewUserMessage(prompt)}}
	saveArchiveState(t, s, &state)
	reply := strings.Repeat("a", 10<<20) + " end"
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: reply}}}}
	saveArchiveState(t, s, &state)
	state.ActiveRun, state.Staged = "", nil
	saveArchiveState(t, s, &state)
	if err := s.RecordInput("run_turn", "late input"); err != nil {
		t.Fatal(err)
	}
	check := func(turn Turn) {
		t.Helper()
		if turn.Prompt != prompt || len(turn.Cells) != 2 || turn.Cells[0].Text != reply || turn.Cells[1].Text != "late input" {
			t.Fatal("large turn lost prompt, answer or late input")
		}
	}
	turn, err := s.ReadTurn(0)
	if err != nil {
		t.Fatal(err)
	}
	check(turn)
	_, page, before, err := HistoryPage(ctx, home, state.ID, -1)
	if err != nil || before != 0 || len(page) != 1 {
		t.Fatalf("turns %d before %d: %v", len(page), before, err)
	}
	check(page[0])
}

func TestLongSessionKeepsDisplayAndActivityHistory(t *testing.T) {
	ctx := t.Context()
	s := New(t.TempDir(), Meta{Project: "/project"})
	defer s.Close()
	if err := s.Save(ctx, core.State{ID: "session_activity", Revision: 1}); err != nil {
		t.Fatal(err)
	}
	var turn Turn
	for range 4096 {
		turn.append("notice", "earlier")
	}
	turn.append("assistant", "last reply")
	if len(turn.Cells) != 4097 || turn.Cells[4096].Text != "last reply" {
		t.Fatal("missing final reply after many events")
	}
	s.data.Commands = make(map[string]ToolActivity)
	for i := range 256 {
		key := fmt.Sprint(i)
		s.data.Commands[key] = ToolActivity{ID: key, Status: "completed"}
	}
	if err := s.UpdateCommand(ToolActivity{ID: "new", Status: "completed"}); err != nil || len(s.Commands()) != 257 {
		t.Fatalf("lost completed command history: %v", err)
	}
	s.data.Compactions = make([]CompactionMarker, 1024)
	if err := s.ReplaceHistory(ctx, nil, nil, Compaction{}); err != nil || len(s.Compactions()) != 1025 {
		t.Fatalf("lost compaction markers: %v", err)
	}
}
