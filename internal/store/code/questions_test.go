package code

import (
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestRecoverInterruptedQuestionAndPersistSkip(t *testing.T) {
	home, ctx := t.TempDir(), t.Context()
	store := New(home, Meta{Project: "/test"})
	state := core.State{ID: "session_test", Revision: 1, ActiveRun: "run_asking", Messages: []model.Message{model.NewUserMessage("Ask")}}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	call := model.ToolCallPart{ToolName: tool.QuestionTool, ToolCallID: "ask", Input: `{"questions":[{"id":"choice","question":"Choose?","options":[{"label":"Yes"}]}]}`}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{call}}}
	state.Pending = []core.Pending{{Call: call}}
	state.Revision++
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopen := func() *Store {
		t.Helper()
		reopened, err := Open(home, state.ID, "/test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := core.OpenSession(ctx, core.NewAgent(nil), reopened, state.ID); err != nil {
			t.Fatal(err)
		}
		return reopened
	}
	first := reopen()
	questions := first.PendingQuestions()
	if len(questions) != 1 || !questions[0].Sync || questions[0].Questions[0].Text != "Choose?" {
		t.Fatalf("pending %+v", questions)
	}
	items, err := List(home, "/test")
	if err != nil || len(items) != 1 || items[0].Questions == nil || items[0].Questions.Blocking != 1 || items[0].Questions.Async != 0 {
		t.Fatalf("unresolved question summary: %+v, %v", items, err)
	}
	if err := first.SkipQuestions(questions[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := reopen()
	defer second.Close()
	items, err = List(home, "/test")
	if err != nil || len(items) != 1 || items[0].Questions == nil || items[0].Questions.Blocking != 0 {
		t.Fatalf("stale question summary: %+v, %v", items, err)
	}
	if len(second.PendingQuestions()) != 0 || second.TurnCount() != 1 {
		t.Fatal("skipped group reopened or created another turn")
	}
	turn, err := second.ReadTurn(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, cell := range turn.Cells {
		if cell.QuestionItemID == questions[0].Questions[0].ItemID && strings.Contains(cell.Text, "Skipped · Choose?") {
			return
		}
	}
	t.Fatalf("missing skipped question %+v", turn.Cells)
}
