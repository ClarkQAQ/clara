package session

import (
	"encoding/json"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestSearchVisibleTextInInternalGoalTurn(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	const project, id, runID = "/project", "session_goal_search", "run_goal_search"
	store := New(home, Meta{Project: project})
	defer store.Close()
	internal := model.NewUserMessage("private goal continuation")
	internal.Metadata = &model.MessageMetadata{Kind: GoalContinuationKind}
	state := core.State{ID: id, Revision: 1, ActiveRun: runID, Messages: []model.Message{internal}}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	state.Revision++
	state.Events = []core.Event{{Sequence: 1, RunID: runID, Kind: "input.steering", Data: json.RawMessage(`"user steering detail"`)}}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "visible goal reply"}}}}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	state.Revision++
	state.ActiveRun, state.Staged = "", nil
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	for text, role := range map[string]string{"user steering detail": "user", "visible goal reply": "assistant", "private goal continuation": ""} {
		page, err := Search(ctx, home, project, id, appwire.SearchQuery{Query: text})
		if err != nil || role == "" && len(page.Matches) != 0 ||
			role != "" && (len(page.Matches) != 1 || page.Matches[0].Role != role) {
			t.Errorf("search %q: %+v, %v", text, page, err)
		}
	}
}
