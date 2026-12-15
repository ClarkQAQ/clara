package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/accountpreference"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/pkg/model"
)

func saveTestProposal(t *testing.T, s *Service, conversation, markdown string) string {
	t.Helper()
	ctx := t.Context()
	if err := s.SetPlanMode(ctx, "one", conversation, true); err != nil {
		t.Fatal(err)
	}
	turn, err := s.Send(ctx, "one", conversation, "Plan the fixture", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, conversation)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Final = "<proposed_plan>\n" + markdown + "\n</proposed_plan>"
	if err := s.finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	return answerMessageKey(turn)
}

func TestCloudPlanDefaultAndExplicitOverride(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	before := ordinaryTest(t, s)
	if before.PlanMode {
		t.Fatal("saved account preference did not disable the default")
	}
	if _, err := s.DB.AccountPreference.Delete().Where(accountpreference.AccountIDEQ("one")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	created := ordinaryTest(t, s)
	if !created.PlanMode {
		t.Fatal("an account without a preference should start in Plan Mode")
	}
	chat, err := s.CreateConversationWithFallback(ctx, "one", "", "", false, "", "override", true, nil, ConversationCreationOptions{PlanMode: new(false)})
	if err != nil || chat.PlanMode {
		t.Fatalf("temporary mode override = %+v, %v", chat, err)
	}
	if _, err := s.CreateConversationWithFallback(ctx, "one", "", "", false, "", "override", true, nil, ConversationCreationOptions{PlanMode: new(true)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed idempotency input = %v", err)
	}
	previous, err := s.Get(ctx, "one", before.ID)
	if err != nil || previous.PlanMode {
		t.Fatalf("existing conversation mode changed = %+v, %v", previous, err)
	}
}

func TestApprovedPlanContinuesInTheSameTurnUntilVerified(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	chat := ordinaryTest(t, s)
	key := saveTestProposal(t, s, chat.ID, "# Verified delivery")
	pending := submitTest(t, s, chat.ID, "Next task", "queue")
	if pending.TurnID != "" {
		t.Fatalf("new task started while approval was pending: %+v", pending)
	}
	turn, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.Get(ctx, "one", chat.ID)
	if err != nil || fresh.PlanMode {
		t.Fatalf("approval did not exit plan mode: %v", err)
	}
	fixture := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if strings.Count(promptLayerText(call, model.MessageRoleUser), "Verified delivery") != 1 {
			t.Error("approved plan is missing or duplicated in execution context")
		}
		return func(yield func(model.StreamPart) bool) {
			if step == 2 {
				if !yield(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "verified", ToolCallName: "update_plan",
					ToolCallInput: `{"plan":[{"step":"Verify delivery","status":"completed"}],"status":"completed","summary":"Checked the delivered fixture."}`}) {
					return
				}
				yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls})
				return
			}
			message := "Only the first step is complete."
			if step > 2 {
				message = "Delivery verified."
			}
			if yield(model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "answer"}) &&
				yield(model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "answer", Delta: message}) &&
				yield(model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "answer"}) {
				yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop})
			}
		}, nil
	}}
	s.Model = fixture
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	plan, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || plan.State != planCompleted || plan.TurnID != turn || plan.Summary != "Checked the delivered fixture." {
		t.Fatalf("finished plan = %+v, %v", plan, err)
	}
	countTest(t, 2, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID)))
	if len(fixture.calls) != 3 {
		t.Fatalf("expected the early answer, verification, and final response, got %d model calls", len(fixture.calls))
	}
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	follow := nextJob(t, s, chat.ID)
	if !follow.plan || follow.planID != "" || follow.turn == turn {
		t.Fatalf("queued task inherited the approved execution: %+v", follow)
	}
}

func TestCloudPlanPauseReviseDiscardAndResume(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	if err := s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).
		SetComposer([]byte(`{"disablePlanModeOnApproval":false}`)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	chat := ordinaryTest(t, s)
	first := saveTestProposal(t, s, chat.ID, "# First")
	turn, err := s.ApprovePlan(ctx, "one", chat.ID, first, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fresh, err := s.Get(ctx, "one", chat.ID); err != nil || !fresh.PlanMode || nextJob(t, s, chat.ID).plan {
		t.Fatalf("expected execution with plan mode preserved for follow-ups: %v", err)
	}
	if err := s.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	finished, err := s.DB.Run.Get(ctx, turn)
	if err != nil || finished.State != run.StateStopped {
		t.Fatalf("plan turn was not stopped by the toggle: %+v, %v", finished, err)
	}
	if queue := queueTest(t, s, chat.ID); len(queue.Messages) != 0 {
		t.Fatalf("approval was requeued as an ordinary message: %+v", queue.Messages)
	}
	if _, _, err := s.ControlPlan(ctx, "one", chat.ID, first, "propose"); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("disabled Plan Mode allowed proposing: %v", err)
	}
	second := saveTestProposal(t, s, chat.ID, "# Second")
	approved, pending, err := ReadConversationPlans(ctx, s.DB.Client, chat)
	if err != nil || approved.ID != first || approved.State != planPaused || pending.ID != second {
		t.Fatalf("found approved=%+v, pending=%+v, err=%v", approved, pending, err)
	}
	if _, _, err := s.ControlPlan(ctx, "one", chat.ID, first, "resume"); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("pending revision should prevent resuming: %v", err)
	}
	if _, _, err := s.ControlPlan(ctx, "one", chat.ID, second, "discard"); err != nil {
		t.Fatal(err)
	}
	approved, resumed, err := s.ControlPlan(ctx, "one", chat.ID, first, "resume")
	if err != nil || approved.State != planRunning || resumed == "" || resumed == turn {
		t.Fatalf("resume = %+v, %q, %v", approved, resumed, err)
	}
	follow := nextJob(t, s, chat.ID)
	if follow.plan || follow.planID != first {
		t.Fatalf("resumed job = %+v", follow)
	}
}

func TestCloudPlanResumesAfterQueuedPause(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	s.Model = Demo{}
	proposal, err := s.Send(ctx, "one", chat.ID, "PLAN_TEST", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	key := answerMessageKey(proposal)
	first := submitTest(t, s, chat.ID, "Next task", "queue")
	second := submitTest(t, s, chat.ID, "Later task", "queue")
	turn, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		queued, err := s.DB.Run.Get(ctx, turn)
		if err != nil || queued.State != run.StateQueued {
			t.Fatalf("turn before pause = %+v, %v", queued, err)
		}
		if err := s.Stop(ctx, "one", chat.ID, false, turn); err != nil {
			t.Fatal(err)
		}
		stopped, err := s.DB.Run.Get(ctx, turn)
		if err != nil || stopped.State != run.StateStopped || len(stopped.Checkpoint) != 0 {
			t.Fatalf("queued turn after pause = %+v, %v", stopped, err)
		}
		plan, resumed, err := s.ControlPlan(ctx, "one", chat.ID, key, "resume")
		if err != nil || plan.State != planRunning || resumed == "" || resumed == turn {
			t.Fatalf("resume = %+v, %q, %v", plan, resumed, err)
		}
		turn = resumed
	}
	if _, repeated, err := s.ControlPlan(ctx, "one", chat.ID, key, "resume"); err != nil || repeated != turn {
		t.Fatalf("repeated resume = %q, %v, want %q", repeated, err, turn)
	}
	if queue := queueTest(t, s, chat.ID); queue.Paused || len(queue.Messages) != 2 ||
		queue.Messages[0].ID != first.MessageID || queue.Messages[1].ID != second.MessageID {
		t.Fatalf("queue after resuming = %+v", queue)
	}
	fixture := &capturedPromptModel{}
	s.Model = fixture
	j := nextJob(t, s, chat.ID)
	// Start separately so run must reload the checkpoint before the first model call.
	if state, err := s.begin(ctx, j); err != nil || state == nil {
		t.Fatalf("begin resumed turn = %+v, %v", state, err)
	}
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(fixture.calls) == 0 {
		t.Fatal("resumed turn never reached the model")
	}
	input := promptLayerText(fixture.calls[0], model.MessageRoleUser)
	requirePromptText(t, input, "# Add a health check")
	if got := strings.Count(input, "Continue executing the approved plan."); got != 1 {
		t.Fatalf("resume instructions in first model call = %d, want 1", got)
	}
	plan, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || plan.State != planCompleted || plan.TurnID != turn || plan.Summary != "Verified the demo plan." {
		t.Fatalf("finished plan = %+v, %v", plan, err)
	}
	countTest(t, 2, s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.RoleEQ("user")))
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	if follow := nextJob(t, s, chat.ID); !follow.plan || follow.planID != "" || follow.turn == turn {
		t.Fatalf("queued task inherited the resumed plan: %+v", follow)
	}
}

func TestTemporaryConversationPlanIsDiscardedWithConversation(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.CreateTemporaryConversation(ctx, "one", "", "")
	if err != nil {
		t.Fatal(err)
	}
	key := saveTestProposal(t, s, chat.ID, "# Temporary")
	if _, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.DiscardTemporaryConversation(ctx, "one", chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ConversationPlan.Get(ctx, key); !ent.IsNotFound(err) {
		t.Fatalf("temporary plan was retained: %v", err)
	}
}

func TestLegacyProposalStillWaitsForApproval(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	key := saveTestProposal(t, s, chat.ID, "# Existing proposal")
	if err := s.DB.ConversationPlan.DeleteOneID(key).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Update().Where(message.KeyEQ(key)).SetPlanProposal(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	result := submitTest(t, s, chat.ID, "Next task", "queue")
	if result.TurnID != "" {
		t.Fatalf("queued work skipped approval: %+v", result)
	}
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	countTest(t, 0, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID), activeRunState()))
	turn, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil || turn == "" {
		t.Fatalf("legacy proposal approval = %q, %v", turn, err)
	}
	plan, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || plan.State != planRunning || plan.TurnID != turn {
		t.Fatalf("legacy proposal did not join the new run: %+v, %v", plan, err)
	}
}
