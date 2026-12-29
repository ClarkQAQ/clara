package plan

import (
	"context"
	"testing"

	"clara/pkg/model"
)

func TestTrackedPlanCompletion(t *testing.T) {
	state := State{Steps: []Step{{Step: "Verify the change", Status: "pending"}}}
	update := UpdateTracked(func(_ context.Context, input Update) error {
		next, err := Validate(state, input)
		if err == nil {
			state = next
		}
		return err
	})
	if _, err := update.Run(t.Context(), model.ToolCall{Input: `{"status":"completed","summary":"Verified"}`}); err == nil {
		t.Fatal("completion accepted an unfinished step")
	}
	result, err := update.Run(t.Context(), model.ToolCall{Input: `{"plan":[{"step":"Verify the change","status":"completed"}]}`})
	if err != nil || result.Content != "Plan updated." {
		t.Fatalf("update steps = %+v, %v", result, err)
	}
	if _, err := update.Run(t.Context(), model.ToolCall{Input: `{"status":"completed"}`}); err == nil {
		t.Fatal("completion accepted an empty verification summary")
	}
	result, err = update.Run(t.Context(), model.ToolCall{Input: `{"status":"completed","summary":"Verified"}`})
	if err != nil || result.Content != "Plan updated." || len(state.Steps) != 1 || state.Steps[0].Status != "completed" {
		t.Fatalf("completed plan = %+v, result = %+v, %v", state, result, err)
	}
}

func TestOrdinaryChecklistRejectsOutcomeOnlyFields(t *testing.T) {
	ctx := t.Context()
	store := &Memory{}
	update := UpdateTool(store)
	result, err := update.Run(ctx, model.ToolCall{Input: `{"plan":[{"step":"Check","status":"in_progress"}]}`})
	if err != nil || result.IsError {
		t.Fatalf("checklist update = %+v, %v", result, err)
	}
	for _, input := range []string{`{}`, `{"plan":[],"summary":"Done"}`, `{"status":"completed","summary":"Verified"}`} {
		if result, err := update.Run(ctx, model.ToolCall{Input: input}); err == nil && !result.IsError {
			t.Errorf("ordinary checklist accepted %s", input)
		}
	}
	if state, _ := store.GetPlan(ctx); len(state.Steps) != 1 || state.Steps[0].Step != "Check" {
		t.Fatalf("invalid update changed the checklist: %+v", state)
	}
}
