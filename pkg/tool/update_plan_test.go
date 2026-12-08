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
