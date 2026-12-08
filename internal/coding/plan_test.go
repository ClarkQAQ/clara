package coding

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"clara/internal/session"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestApprovedPlanWaitPauseAndRestore(t *testing.T) {
	const objective = "Verify the result with the user"
	const document = "# Verification\n\n- Check the result with the user."
	step := 0
	fixture := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		step++
		switch step {
		case 1:
			return demoText("<proposed_plan>\n" + document + "\n</proposed_plan>"), nil
		case 2:
			if !strings.Contains(contextText(call.Prompt), document) {
				return nil, errors.New("approved document missing from execution")
			}
			return toolReply("request_user_input", map[string]any{
				"questions": []Question{{ID: "check", Question: "Has the result been verified?"}},
			}, step), nil
		case 3:
			boundary := call.Prompt[prompt.ActiveTurn(call.Prompt)].Metadata
			if !strings.Contains(contextText(call.Prompt), document) ||
				boundary == nil || boundary.Kind != model.MessageKindInternalTurn {
				return nil, errors.New("approved plan missing from resumed request")
			}
			return demoText("Still verifying."), nil
		case 4:
			return toolReply("update_plan", map[string]any{"status": "completed", "summary": "Verified",
				"plan": []map[string]string{{"step": "Check the result", "status": "completed"}}}, step), nil
		default:
			return demoText("Verified."), nil
		}
	}}
	c, host := testHost(t, t.TempDir(), fixture)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	planning, err := c.Start(ctx, prompt.Plan, objective, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := planning.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	meta := c.Store.Meta()
	if meta.Plan != nil || meta.PendingPlan == nil || meta.PendingPlan.ID != planning.ID || step != 1 {
		t.Fatalf("unexpected plan before approval: %+v", meta)
	}
	run, err := c.ApprovePlan(ctx, "", planning.ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Questions.Requests:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	wait, endWait := context.WithDeadline(ctx, time.Now())
	defer endWait()
	if _, err := run.Wait(wait); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait result: %v", err)
	}
	if active := c.Store.Meta().Plan; active == nil || active.Status != session.PlanActive || c.Session.Active() != run {
		t.Fatalf("observation timeout changed the plan or run: %+v", active)
	}
	if err := c.SetPlanMode(false); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupt result: %v", err)
	}
	sessionID, workspace := c.Session.ID(), c.Workspace
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(host.Config.Home, sessionID, workspace.Root)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := host.Open(ctx, workspace, store, NewQuestions(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	meta = store.Meta()
	if meta.PlanMode == nil || *meta.PlanMode || meta.Plan == nil || meta.Plan.Status != session.PlanPaused {
		t.Fatalf("restored plan: %+v", meta)
	}
	if err := resumed.SetPlanMode(true); err != nil {
		t.Fatal(err)
	}
	run, err = resumed.ResumePlan(ctx, planning.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	meta = store.Meta()
	if meta.PlanMode == nil || !*meta.PlanMode || meta.Plan == nil || meta.Plan.Status != session.PlanCompleted || meta.Plan.Summary != "Verified" || step != 5 {
		t.Fatalf("completed plan after %d requests: %+v", step, meta)
	}
	turn, err := store.ReadTurn(2)
	if err != nil || !turn.Internal || turn.Planning || turn.PlanID != planning.ID {
		t.Fatalf("resumed worker turn %+v (%v)", turn, err)
	}
}

func TestApprovedPlanTerminalErrorBlocksContinuation(t *testing.T) {
	failure := errors.New("fixture provider failure")
	requests := 0
	fixture := fixtureModel{reply: func(model.Call) (*model.Response, error) {
		requests++
		if requests == 1 {
			return demoText("<proposed_plan>\n# Verify the work\n</proposed_plan>"), nil
		}
		return nil, failure
	}}
	c, _ := testHost(t, t.TempDir(), fixture)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	planning, err := c.Start(ctx, prompt.Plan, "Keep the plan after failures", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := planning.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	run, err := c.ApprovePlan(ctx, "", planning.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); !errors.Is(err, failure) {
		t.Fatalf("run result: %v", err)
	}
	if state := c.Store.Meta().Plan; state == nil || state.Status != session.PlanBlocked || state.Summary != failure.Error() || requests != 2 {
		t.Fatalf("terminal failure produced %d requests and plan %+v", requests, state)
	}
}
