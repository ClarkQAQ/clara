package terminal

import (
	"context"
	"strings"
	"testing"
	"time"

	"clara/internal/session"
	"clara/pkg/core/prompt"
	"clara/pkg/tool"
)

func TestPlanModeAndPendingProposalRestore(t *testing.T) {
	a := testApp(t)
	a.setPlanMode(true)
	a.submit("Review the workspace.\n\n<proposed_plan>\n# Test the result\n</proposed_plan>")
	finishGoalViewTurn(t, a)
	meta := a.conv.Store.Meta()
	if meta.PendingPlan == nil || meta.Plan != nil || a.picker == nil || a.picker.kind != planPicker {
		t.Fatalf("proposal was not shown: %+v", meta)
	}
	a.picker = nil
	a.setPlanMode(false)
	if err := a.conv.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(a.host.Config.Home, meta.ID, a.space.Root)
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := a.host.Open(t.Context(), a.space, store, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.conv = nil
	if err := a.install(operationResult{conv: conversation, resumed: true}); err != nil {
		t.Fatal(err)
	}
	if a.mode != prompt.Execute || a.picker != nil {
		t.Fatal("reopening did not retain the off state")
	}
	a.setPlanMode(true)
	if a.picker == nil || !strings.Contains(a.picker.preview, "# Test the result") {
		t.Fatal("re-enabling did not restore the pending proposal")
	}
}

func TestLegacyGoalIsTranscriptOnly(t *testing.T) {
	a := testApp(t)
	if _, err := a.conv.Store.SaveGoal(tool.GoalState{Status: tool.GoalActive, Objective: "Legacy work"}); err != nil {
		t.Fatal(err)
	}
	a.submit("/continue")
	if a.run != nil || a.conv.Store.Meta().Plan != nil || strings.Contains(a.statusLine(), "Goal") {
		t.Fatal("a legacy goal became an executable plan")
	}
}

func finishGoalViewTurn(t *testing.T, a *app) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for a.run != nil {
		select {
		case event := <-a.events:
			a.onRunEvent(event)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
