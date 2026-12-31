package terminal

import (
	"context"
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/goal"
	"clara/pkg/tui"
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
	conversation, err := a.host.Open(t.Context(), a.space, store, nil)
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

func TestContinueApprovedPlanBeforePersistentWork(t *testing.T) {
	a := testApp(t)
	a.setPlanMode(true)
	a.submit("Plan the change.\n<proposed_plan>\n# Verify the change\n</proposed_plan>")
	finishGoalViewTurn(t, a)
	if a.picker == nil || a.picker.kind != planPicker {
		t.Fatal("missing plan approval")
	}
	a.picker = nil
	a.submit("/model persistent")
	a.submit("/run continue")
	if a.run != nil {
		t.Fatal("Persistent work bypassed a pending proposal")
	}
	a.conv.Host.Models = func(context.Context, string) (model.LanguageModel, error) {
		return cacheStatusModel{gate: make(chan struct{})}, nil
	}
	if err := a.conv.ChangeModel(t.Context(), "demo", ""); err != nil {
		t.Fatal(err)
	}
	a.editor.replace("Keep this draft")
	a.selectPlanAction("implement", "")
	if a.run == nil || !a.runHasPlan || a.mode != prompt.Execute || a.editor.text != "Keep this draft" {
		t.Fatal("approval should switch to execution and keep the draft")
	}
	a.handle(tui.Key{Code: "backtab"})
	if a.mode != prompt.Execute || strings.Contains(a.statusLine(), "Executing") {
		t.Fatal("active execution restored Plan mode or duplicated the activity indicator")
	}
	a.submit("/plan pause")
	finishGoalViewTurn(t, a)
	if !strings.Contains(a.statusLine(), "Paused (/plan continue)") {
		t.Fatalf("missing Agent mode resume hint: %q", a.statusLine())
	}
	a.submit("/run continue")
	if a.run == nil || !a.runHasPlan || a.mode != prompt.Execute {
		t.Fatal("Persistent mode did not resume the approved plan")
	}
	if err := a.conv.Store.ReviewPlan(t.Context(), a.conv.Store.Meta().Plan.ID, "blocked", "Check the target"); err != nil {
		t.Fatal(err)
	}
	a.interrupt()
	finishGoalViewTurn(t, a)
	a.setPlanMode(true)
	if !strings.Contains(a.statusLine(), "Plan mode · Blocked (/plan continue)") {
		t.Fatalf("missing Plan mode resume hint: %q", a.statusLine())
	}
	a.submit("/plan continue")
	if a.run == nil || !a.runHasPlan || a.mode != prompt.Plan {
		t.Fatal("resuming a blocked plan changed the input mode")
	}
	a.handle(tui.Key{Code: "backtab"})
	finishGoalViewTurn(t, a)
	if a.mode != prompt.Execute || a.conv.Store.Meta().Plan.Status != session.PlanPaused {
		t.Fatal("manually leaving Plan mode should pause the approved plan")
	}
}

func TestLegacyGoalIsTranscriptOnly(t *testing.T) {
	a := testApp(t)
	if _, err := a.conv.Store.SaveGoal(goal.State{Status: goal.Active, Objective: "Legacy work"}); err != nil {
		t.Fatal(err)
	}
	a.submit("/run continue")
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

func TestProposePlanConvertsExistingReplyOnce(t *testing.T) {
	a := testApp(t)
	a.setPlanMode(true)
	a.submit("Review the release")
	finishGoalViewTurn(t, a)
	a.editor.replace("Follow-up draft")
	a.submit("/plan propose")
	if a.picker == nil || a.picker.kind != planPicker || a.picker.preview != "Demo response: Review the release" {
		t.Fatalf("missing approval for the existing reply %+v", a.picker)
	}
	a.view.rebuild()
	rows := a.view.Buffer.String()
	if !strings.Contains(rows, "Proposed Plan") || strings.Count(rows, a.picker.preview) != 1 {
		t.Fatalf("unexpected conversion %q", rows)
	}
	a.handle(tui.Key{Code: "escape"})
	for _, line := range []string{"/plan discard extra", "/plan\ndiscard"} {
		a.submit(line)
		if a.conv.Store.Meta().PendingPlan == nil || a.editor.text != line {
			t.Fatalf("%q discarded the pending proposal or lost the input", line)
		}
	}
	a.editor.replace("Follow-up draft")
	a.submit("/plan discard")
	a.submit("/plan propose")
	if a.conv.Store.TurnCount() != 1 || a.run != nil || a.picker != nil || a.conv.Store.Meta().PendingPlan != nil || a.editor.text != "Follow-up draft" {
		t.Fatal("discarding and re-proposing created extra work or lost the draft")
	}
}
