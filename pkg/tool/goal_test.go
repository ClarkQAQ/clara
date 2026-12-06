package tool_test

import (
	"errors"
	"fmt"
	"testing"

	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

func ExampleNewGoal() {
	var saved tool.GoalState
	goal := tool.NewGoal(saved, func(state tool.GoalState) error {
		saved = state
		return nil
	})
	if err := goal.Start("Verify the release", 100, 3); err != nil {
		panic(err)
	}
	if err := goal.RecordUsage(model.Usage{TotalTokens: 12}); err != nil {
		panic(err)
	}
	reopened := tool.NewGoal(saved, nil)
	fmt.Println(reopened.State().Status, reopened.State().TokensUsed)
	// Output: active 12
}

func TestGoalSaveFailurePreservesLastState(t *testing.T) {
	unavailable := errors.New("write unavailable")
	fail := false
	var saved tool.GoalState
	goal := tool.NewGoal(saved, func(state tool.GoalState) error {
		if fail {
			return unavailable
		}
		saved = state
		return nil
	})
	if err := goal.Start("Verify the release", 10, 1); err != nil {
		t.Fatal(err)
	}
	fail = true
	before := saved
	if err := goal.Pause(); !errors.Is(err, unavailable) || goal.State() != before {
		t.Fatalf("pause changed state on failure: %+v (%v)", goal.State(), err)
	}
	if err := goal.Replace("New objective", 0, 0); !errors.Is(err, unavailable) || goal.State() != before {
		t.Fatalf("replacement changed state on failure: %+v (%v)", goal.State(), err)
	}
	if err := goal.Cancel(); !errors.Is(err, unavailable) || goal.State() != before {
		t.Fatalf("cancellation changed state on failure: %+v (%v)", goal.State(), err)
	}
	if got, ok, err := goal.Advance(); !errors.Is(err, unavailable) || ok || got != before {
		t.Fatalf("advance changed state on failure: %+v (%v, %v)", got, ok, err)
	}
	if err := goal.RecordUsage(model.Usage{TotalTokens: 10}); !errors.Is(err, unavailable) || goal.State() != before {
		t.Fatalf("usage changed state on failure: %+v (%v)", goal.State(), err)
	}
	if _, err := goal.Update().Run(t.Context(), model.ToolCall{Input: `{"status":"completed","summary":"Verified"}`}); !errors.Is(err, unavailable) || goal.State() != before {
		t.Fatalf("completion changed state on failure: %+v (%v)", goal.State(), err)
	}
	fail = false
	if _, ok, err := goal.Advance(); err != nil || !ok || saved.TurnsUsed != 1 {
		t.Fatalf("did not reserve continuation: %+v (%v, %v)", saved, ok, err)
	}
	if _, ok, err := goal.Advance(); err != nil || ok || saved.Status != tool.GoalExhausted {
		t.Fatalf("turn exhaustion not saved: %+v (%v, %v)", saved, ok, err)
	}
}

func TestGoalReplacementResetsProgress(t *testing.T) {
	old := tool.GoalState{
		Objective: "Previous objective", Status: tool.GoalPaused, TokenBudget: 100, TokensUsed: 30,
		TurnBudget: 5, TurnsUsed: 3, Summary: "Partial progress", Blocker: "A blocker", BlockerTurns: 2,
	}
	goal := tool.NewGoal(old, nil)
	if err := goal.Start("New objective", 0, 0); !errors.Is(err, errs.ErrBusy) || goal.State() != old {
		t.Fatalf("start over a paused goal: %+v (%v)", goal.State(), err)
	}
	if err := goal.Replace(" ", 0, 0); !errors.Is(err, errs.ErrConflict) || goal.State() != old {
		t.Fatalf("replace with an invalid objective: %+v (%v)", goal.State(), err)
	}
	if err := goal.Replace(" New objective ", 0, 0); err != nil {
		t.Fatal(err)
	}
	if got, want := goal.State(), (tool.GoalState{Objective: "New objective", Status: tool.GoalActive}); got != want {
		t.Fatalf("replacement = %+v, want %+v", got, want)
	}
	if err := goal.Cancel(); err != nil || goal.State() != (tool.GoalState{}) {
		t.Fatalf("cancel: %+v (%v)", goal.State(), err)
	}
	if _, continued, err := goal.Advance(); err != nil || continued {
		t.Fatalf("cancelled goal continued: %t (%v)", continued, err)
	}
	if err := goal.Resume(); !errors.Is(err, errs.ErrConflict) {
		t.Fatalf("resume cancelled goal: %v", err)
	}
}
