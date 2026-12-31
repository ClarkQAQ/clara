package code

import (
	"encoding/json"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/question"
)

func TestInterruptedDirectQuestionDoesNotCreateReceipt(t *testing.T) {
	store := New(t.TempDir(), Meta{Project: "/test"})
	defer store.Close()
	ctx := t.Context()
	call := model.ToolCallPart{ToolName: question.Ask, ToolCallID: "ask", Input: `{"questions":[{"id":"choice","text":"Choose?"}]}`}
	state := core.State{ID: "session_test", Revision: 1, ActiveRun: "run_asking", Messages: []model.Message{model.NewUserMessage("Ask")},
		Staged: []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{call}}}, Pending: []core.Pending{{Call: call}}}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	chat, err := core.OpenSession(ctx, core.NewAgent(nil), store, state.ID)
	if err != nil {
		t.Fatal(err)
	}
	messages := chat.Messages()
	receipt, ok := model.AsMessagePart[model.ToolResultPart](messages[len(messages)-1].Content[0])
	if !ok || receipt.Output.GetType() != model.ToolResultContentTypeError || len(store.PendingQuestions()) != 0 {
		t.Fatalf("unexpected question recovery: %+v", messages)
	}
}

func TestRecoverInterruptedScriptQuestionAndPersistSkip(t *testing.T) {
	home, ctx := t.TempDir(), t.Context()
	store := New(home, Meta{Project: "/test"})
	state := core.State{ID: "session_test", Revision: 1, ActiveRun: "run_asking", Messages: []model.Message{model.NewUserMessage("Ask")}}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	call := model.ToolCallPart{ToolName: "codemode", ToolCallID: "script", Input: `{"code":"return await tools.clara__question__ask({questions:[{id:'choice',text:'Choose?'}]})"}`}
	meta, err := json.Marshal(core.ScriptMetadata{ID: "script", Calls: []core.ScriptReceipt{{
		ID: "ask", Name: question.Ask, Args: json.RawMessage(`{"questions":[{"id":"choice","text":"Choose?"}]}`),
		Text: `{"status":"posted","question_id":"posted"}`,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	result := model.ToolResultPart{ToolCallID: call.ToolCallID, ClientMetadata: string(meta), Output: model.ToolResultOutputContentText{Text: "Waiting for user input."}}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{call}}}
	state.Pending = []core.Pending{{Call: call, Result: &result}}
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

func TestInterruptedScriptPreservesPropertyOrderOnDisk(t *testing.T) {
	home, ctx := t.TempDir(), t.Context()
	const journal = `{"journal":{"calls":[{"args":{"z":1,"a":2},"value":{"d":3,"b":4}}]}}`
	store := New(home, Meta{Project: "/test"})
	state := core.State{ID: "session_wait", Revision: 1, ActiveRun: "run_script",
		Script: []byte(journal), Messages: []model.Message{model.NewUserMessage("Run")}}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(home, state.ID, "/test")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restored, err := reopened.Load(ctx, state.ID)
	if err != nil || string(restored.Script) != journal || restored.ActiveRun != state.ActiveRun {
		t.Fatalf("restored script %s, active run %s, error %v", restored.Script, restored.ActiveRun, err)
	}
}
