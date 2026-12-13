package tool

import (
	"context"
	"testing"

	"clara/pkg/model"
)

func TestTrackedPlanCompletion(t *testing.T) {
	state := PlanState{Steps: []PlanStep{{Step: "Verify the change", Status: "pending"}}}
	update := UpdateTrackedPlan(func(_ context.Context, input PlanUpdate) error {
		next, err := ValidatePlanUpdate(state, input)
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
	store := &MemoryPlan{}
	update := UpdatePlan(store)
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

func TestPlanExplorationAuthorizesOnlyReadOnlyMCP(t *testing.T) {
	server := MCPTools{Server: "fixture"}
	items := append(server.resourceTools(),
		server.remoteTool(MCPTool{Server: "fixture", Name: "inspect", ReadOnly: true}),
		server.remoteTool(MCPTool{Server: "fixture", Name: "change"}))
	for _, item := range items {
		info := item.Info()
		err := PlanExploration(t.Context(), info, model.ToolCall{})
		if (err != nil) != (info.Name == "mcp__fixture__change") {
			t.Errorf("unexpected authorization for %s: %v", info.Name, err)
		}
	}
}
