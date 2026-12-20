package coding

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	session "clara/internal/store/code"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	acp "github.com/coder/acp-go-sdk"
)

func approvedDocumentCount(call model.Call, document string) int {
	count := 0
	for _, message := range call.Prompt {
		if message.Role == model.MessageRoleUser {
			count += strings.Count(session.Text(message), document)
		}
	}
	return count
}

func TestACPPlanModeAfterApproval(t *testing.T) {
	const document = "# Verification\n\n- Check the result with the user."
	for _, tc := range []struct {
		name string
		mode *bool
	}{
		{"legacy", nil},
		{"keep", new(true)},
		{"disable", new(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := 0
			c, _ := testHost(t, t.TempDir(), fixtureModel{reply: func(call model.Call) (*model.Response, error) {
				step++
				if step == 1 {
					return demoText("<proposed_plan>\n" + document + "\n</proposed_plan>"), nil
				}
				if approvedDocumentCount(call, document) != 1 {
					return nil, errors.New("missing or duplicated approval document")
				}
				if step == 2 {
					return toolReply("update_plan", map[string]any{"status": "completed", "summary": "Verified",
						"plan": []map[string]string{{"step": "Check the result", "status": "completed"}}}, step), nil
				}
				return demoText("Verified."), nil
			}})
			finish(t, c, prompt.Plan, "Verify the result")
			entry := acpConversation{chat: c, planExtension: true}
			pending := c.Store.Meta().PendingPlan
			if pending == nil {
				t.Fatal("missing pending plan")
			}
			req := acp.PromptRequest{Meta: map[string]any{appwire.ApprovePlan: pending.ID}}
			wantPrompt := "Implement the approved plan and verify its acceptance criteria.\n\n" + document
			if tc.mode != nil {
				req.Meta[appwire.PlanModeAfterApproval] = *tc.mode
				wantPrompt = "Please implement the plan."
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			ctx, call, err := entry.configurePrompt(ctx, req, true)
			if err != nil {
				t.Fatal(err)
			}
			run, err := c.Session.Start(ctx, call)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := run.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			meta := c.Store.Meta()
			if meta.PlanMode == nil || *meta.PlanMode != (tc.mode == nil || *tc.mode) || meta.Plan == nil || meta.Plan.Status != session.PlanCompleted {
				t.Fatalf("unexpected plan after approval: %+v", meta)
			}
			turn, err := c.Store.ReadTurn(1)
			if err != nil || turn.Prompt != wantPrompt {
				t.Fatalf("approval prompt = %q, %v", turn.Prompt, err)
			}
		})
	}
}

func TestRejectedACPApprovalKeepsPlanMode(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), fixtureModel{reply: func(model.Call) (*model.Response, error) {
		return demoText("<proposed_plan>\n# Verify the result\n</proposed_plan>"), nil
	}})
	finish(t, c, prompt.Plan, "Verify the result")
	entry := acpConversation{chat: c, planExtension: true}
	pending := c.Store.Meta().PendingPlan
	if pending == nil {
		t.Fatal("missing pending plan")
	}
	req := acp.PromptRequest{Meta: map[string]any{appwire.ApprovePlan: "stale", appwire.PlanModeAfterApproval: false}}
	if _, _, err := entry.configurePrompt(t.Context(), req, true); err == nil {
		t.Fatal("approved an unknown plan")
	}
	req.Meta[appwire.ApprovePlan] = pending.ID
	ctx, call, err := entry.configurePrompt(t.Context(), req, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.DiscardPlan(pending.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.Start(ctx, call); err == nil {
		t.Fatal("approved a plan discarded before execution")
	}
	if mode := c.Store.Meta().PlanMode; mode == nil || !*mode {
		t.Fatal("rejected approval disabled Plan Mode")
	}
}

func TestApprovedPlanWaitPauseAndRestore(t *testing.T) {
	const objective = "Verify the result with the user"
	const document = "# Verification\n\n- Check the result with the user."
	step := 0
	var proposal model.Call
	fixture := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		step++
		if step >= 2 && approvedDocumentCount(call, document) != 1 {
			return nil, errors.New("missing or duplicated approval body")
		}
		switch step {
		case 1:
			proposal = call
			return demoText("<proposed_plan>\n" + document + "\n</proposed_plan>"), nil
		case 2:
			if len(call.Prompt) < len(proposal.Prompt) || !reflect.DeepEqual(proposal.Prompt, call.Prompt[:len(proposal.Prompt)]) ||
				!reflect.DeepEqual(proposal.Tools, call.Tools) {
				return nil, errors.New("approval changed the prompt prefix or tool definitions")
			}
			if !strings.Contains(contextText(call.Prompt[len(proposal.Prompt):]), "Current mode: execute") {
				return nil, errors.New("approval omitted the execution mode change")
			}
			return toolReply("request_user_input", map[string]any{
				"questions": []Question{{ID: "check", Question: "Has the result been verified?"}},
			}, step), nil
		case 3:
			boundary := call.Prompt[prompt.ActiveTurn(call.Prompt)].Metadata
			if boundary == nil || boundary.Kind != model.MessageKindInternalTurn {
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
	c.Host.Config.DisablePlanModeOnApproval = new(false)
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
	if active := c.Store.Meta(); active.PlanMode == nil || !*active.PlanMode ||
		active.Plan == nil || active.Plan.Status != session.PlanActive || c.Session.Active() != run {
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
	if _, err := c.ApprovePlan(ctx, "", "stale"); err == nil {
		t.Fatal("accepted a stale approval")
	}
	if mode := c.Store.Meta().PlanMode; mode == nil || !*mode {
		t.Fatal("failed approval changed the input mode")
	}
	run, err := c.ApprovePlan(ctx, "", planning.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); !errors.Is(err, failure) {
		t.Fatalf("run result: %v", err)
	}
	if mode := c.Store.Meta().PlanMode; mode == nil || *mode {
		t.Fatal("approved execution should keep the input in Agent mode even after a model error")
	}
	if state := c.Store.Meta().Plan; state == nil || state.Status != session.PlanBlocked || state.Summary != failure.Error() || requests != 2 {
		t.Fatalf("terminal failure produced %d requests and plan %+v", requests, state)
	}
}

func TestApprovedPlanRestoresMissingDocumentOnce(t *testing.T) {
	const document = "# Approved task\n\n- Verify the final result."
	options := preparation{tracked: &planRun{document: document}}
	history := []model.Message{model.NewUserMessage("Implement the approved plan.\n\n" + document)}
	if len(options.withApprovedPlan(history, nil)) != 0 {
		t.Fatal("approval message already contains the full document")
	}
	history = []model.Message{model.NewUserMessage("Prior conversation handoff:\nwork in progress"), continuePlan("Continue.")}
	fragments := options.withApprovedPlan(history, nil)
	fragments = options.withApprovedPlan(history, fragments)
	if len(fragments) != 1 || fragments[0].Kind != "approved_plan" || fragments[0].Text != document {
		t.Fatalf("handoff did not restore exactly one full document: %+v", fragments)
	}
}
