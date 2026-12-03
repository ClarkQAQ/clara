package session

import (
	"encoding/json"
	"fmt"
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

func TestSearchPaginationAcrossSharedTurn(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	const project, term = "/project", "literal_%'"
	parent := New(home, Meta{Project: project})
	defer parent.Close()
	state := core.State{ID: "session_search_parent"}
	addTurn := func(index int) {
		t.Helper()
		state.ActiveRun = fmt.Sprintf("run_%02d", index)
		state.Messages = append(state.Messages, model.NewUserMessage("search "+term))
		state.Revision++
		if err := parent.Save(ctx, state); err != nil {
			t.Fatal(err)
		}
		state.ActiveRun = ""
		state.Revision++
		if err := parent.Save(ctx, state); err != nil {
			t.Fatal(err)
		}
	}
	addTurn(0)
	child, err := parent.Fork(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	for index := 1; index < searchPageSize; index++ {
		addTurn(index)
	}
	query := appwire.SearchQuery{Query: term, Scope: "project"}
	head, err := Search(ctx, home, project, "", query)
	if err != nil || len(head.Matches) != searchPageSize || head.Next == nil || head.Next.TurnID != "run_00" {
		t.Fatalf("first page: %+v, %v", head, err)
	}
	query.Cursor = head.Next
	tail, err := Search(ctx, home, project, "", query)
	if err != nil || len(tail.Matches) != 1 || tail.Next != nil || tail.Matches[0].TurnID != "run_00" ||
		tail.Matches[0].SessionID <= head.Next.SessionID {
		t.Fatalf("second page: %+v, %v", tail, err)
	}
	current, err := Search(ctx, home, project, child.Meta().ID, appwire.SearchQuery{Query: term})
	if err != nil || len(current.Matches) != 1 || current.Matches[0].SessionID != child.Meta().ID ||
		current.Matches[0].Role != "user" || current.Matches[0].Snippet != "search "+term {
		t.Fatalf("current session: %+v, %v", current, err)
	}
}
