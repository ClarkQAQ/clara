package code

import (
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

func TestCodeRetiredToolStopsOnlyItsTurn(t *testing.T) {
	home := t.TempDir()
	store := New(home, Meta{Project: "/test"})
	ctx := t.Context()
	call := model.ToolCallPart{ToolCallID: "pending", ToolName: "codemode", Input: "{}"}
	state := core.State{ID: id.New("session"), Revision: 1, ActiveRun: id.New("run"), Messages: []model.Message{model.NewUserMessage("original request")},
		Pending: []core.Pending{{Call: call}},
		Staged:  []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{call}}},
		Script:  []byte(`{"id":"script","journal":{"calls":[{"name":"glob","status":"queued"}]}}`),
	}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenTarget(ctx, home, state.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	session, err := core.OpenSession(ctx, core.NewAgent(nil), store, state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if next, err := session.ResumeScript(ctx, core.AgentStreamCall{}); err != nil || next != nil {
		t.Fatalf("retired tool resumed: %v %v", next, err)
	}
	if store.TurnCount() != 1 || store.ActiveTurn() != nil {
		t.Fatal("session did not settle")
	}
	saved, err := store.Load(ctx, state.ID)
	if err != nil || len(saved.Script) > 0 || len(saved.Pending) > 0 || saved.ActiveRun != "" || len(saved.Messages) != 3 {
		t.Fatalf("history or pending state: %+v, %v", saved, err)
	}
}
