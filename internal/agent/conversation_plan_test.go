package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/pkg/model"
	"clara/pkg/tool"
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

func TestCloudPlanTimeAcrossRunsAndWorkerRecovery(t *testing.T) {
	s := testService(t)
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		chat := ordinaryTest(t, s)
		key := saveTestProposal(t, s, chat.ID, "# Verify")
		check := func(want int64, running bool) {
			t.Helper()
			p, err := s.DB.ConversationPlan.Get(ctx, key)
			if err != nil || p.DurationMs == nil || *p.DurationMs != want || (p.RunningSince != 0) != running {
				t.Fatalf("expected %d ms, running=%v, got %+v, %v", want, running, p, err)
			}
		}
		if _, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		check(0, false)
		j := nextJob(t, s, chat.ID)
		state := startedContinueFixture(t, s, j)
		time.Sleep(1500 * time.Millisecond)
		if err := s.save(ctx, j, state); err != nil {
			t.Fatal(err)
		}
		check(1500, true)
		time.Sleep(time.Hour)
		state, err := s.begin(ctx, j)
		if err != nil || state == nil {
			t.Fatalf("resume checkpoint: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
		if err := s.finish(ctx, j, state, "stopped", ""); err != nil {
			t.Fatal(err)
		}
		check(2000, false)
		time.Sleep(time.Hour)
		if _, _, err := s.ControlPlan(ctx, "one", chat.ID, key, "resume"); err != nil {
			t.Fatal(err)
		}
		check(2000, false)
		j = nextJob(t, s, chat.ID)
		state, err = s.begin(ctx, j)
		if err != nil || state == nil {
			t.Fatalf("resume plan: %v", err)
		}
		time.Sleep(3 * time.Second)
		state.PlanOutcome, state.Final = planCompleted, "Verified."
		if err := s.finish(ctx, j, state, "completed", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		check(5000, false)
	})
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
				if !yield(fixtureToolCall("verified", "update_plan", `{"plan":[{"step":"Verify delivery","status":"completed"}],"status":"completed","summary":"Checked the delivered fixture."}`)) {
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
		if err := s.Stop(ctx, "one", chat.ID, true, turn); err != nil {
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

func interruptTestPlan(t *testing.T, s *Service, conversation, status string) *ent.ConversationPlan {
	t.Helper()
	ctx := t.Context()
	key := saveTestProposal(t, s, conversation, "# Install on device")
	turn, err := s.ApprovePlan(ctx, "one", conversation, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, conversation)
	state := startedContinueFixture(t, s, j)
	update := tool.PlanUpdate{Steps: []tool.PlanStep{
		{Step: "Prepare package", Status: "completed"},
		{Step: "Check device", Status: "in_progress"},
	}}
	if status == planBlocked {
		update.Status, update.Summary = planBlocked, "Device offline"
	}
	if err := s.updateTrackedPlan(ctx, j, state, update); err != nil {
		t.Fatal(err)
	}
	if status == planBlocked {
		err = s.finish(ctx, j, state, "completed", "")
	} else {
		err = s.Stop(ctx, "one", conversation, false, turn)
	}
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || plan.State != status {
		t.Fatalf("interrupted plan = %+v, %v", plan, err)
	}
	return plan
}

func TestDirectMessageResumesApprovedPlan(t *testing.T) {
	for _, status := range []string{planPaused, planBlocked} {
		t.Run(status, func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			chat := ordinaryTest(t, s)
			previous := interruptTestPlan(t, s, chat.ID, status)
			result := submitTest(t, s, chat.ID, "Device is back", "steer")
			resumed := nextJob(t, s, chat.ID)
			if resumed.planID != previous.ID || resumed.plan || resumed.turn == previous.TurnID || resumed.turn != result.TurnID {
				t.Fatalf("resumed job = %+v", resumed)
			}
			plan, err := s.DB.ConversationPlan.Get(ctx, previous.ID)
			if err != nil || plan.State != planRunning || plan.TurnID != resumed.turn || plan.Summary != "" {
				t.Fatalf("resumed plan = %+v, %v", plan, err)
			}
			countTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(resumed.turn), event.KindEQ("plan.changed")))
			fixture := &capturedPromptModel{}
			s.Model = fixture
			if err := s.run(ctx, resumed); err != nil {
				t.Fatal(err)
			}
			input := promptLayerText(fixture.calls[0], model.MessageRoleUser)
			requirePromptText(t, input, "# Install on device", "Prepare package", "Check device", "Continue executing the approved plan.", "Device is back")
			countTest(t, 1, s.DB.Message.Query().Where(message.TurnIDEQ(resumed.turn), message.RoleEQ("user")))
			plan, err = s.DB.ConversationPlan.Get(ctx, previous.ID)
			if err != nil || plan.State != planCompleted || plan.TurnID != resumed.turn {
				t.Fatalf("finished plan = %+v, %v", plan, err)
			}
			submitTest(t, s, chat.ID, "Unrelated task", "steer")
			if nextJob(t, s, chat.ID).planID != "" {
				t.Fatal("completed plan resumed")
			}
		})
	}
}

func TestPlanResumeWithPausedQueue(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	plan := interruptTestPlan(t, s, chat.ID, planPaused)
	queued := submitTest(t, s, chat.ID, "Later", "queue")
	if err := s.Blobs.Write(ctx, "one", "/log.txt", []byte("online"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	in := SubmitInput{Paths: []string{"/log.txt"}, RequestID: "attachment"}
	if _, err := s.Submit(ctx, "one", chat.ID, in); !errors.Is(err, ErrQueuePaused) {
		t.Fatalf("missing queue confirmation = %v", err)
	}
	if current, err := s.DB.ConversationPlan.Get(ctx, plan.ID); err != nil || current.State != planPaused || current.TurnID != plan.TurnID {
		t.Fatalf("rejected submission changed plan = %+v, %v", current, err)
	}
	in.QueueAction, in.QueueVersion = "keep", queueTest(t, s, chat.ID).Version
	first, err := s.Submit(ctx, "one", chat.ID, in)
	if err != nil || nextJob(t, s, chat.ID).planID != plan.ID {
		t.Fatalf("attachment did not resume plan: %+v, %v", first, err)
	}
	if q := queueTest(t, s, chat.ID); q.Paused || len(q.Messages) != 1 || q.Messages[0].ID != queued.MessageID {
		t.Fatalf("kept queue = %+v", q)
	}
	startedContinueFixture(t, s, nextJob(t, s, chat.ID))
	if err := s.Stop(ctx, "one", chat.ID, false, first.TurnID); err != nil {
		t.Fatal(err)
	}
	if retry, err := s.Submit(ctx, "one", chat.ID, in); err != nil || retry.TurnID != first.TurnID {
		t.Fatalf("retried submission = %+v, %v", retry, err)
	}
	countTest(t, 0, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID), activeRunState()))
	_, err = s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "Progress?", ReplyTo: plan.ID,
		QueueAction: "clear", QueueVersion: queueTest(t, s, chat.ID).Version})
	if err != nil || nextJob(t, s, chat.ID).planID != plan.ID {
		t.Fatalf("quoted question did not resume plan: %v", err)
	}
	if q := queueTest(t, s, chat.ID); q.Paused || len(q.Messages) != 0 {
		t.Fatalf("cleared queue = %+v", q)
	}
}

func TestMessagesThatLeaveApprovedPlanInactive(t *testing.T) {
	for _, scenario := range []string{"planning", "pending", "discarded", "queue"} {
		t.Run(scenario, func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			chat := ordinaryTest(t, s)
			plan := interruptTestPlan(t, s, chat.ID, planBlocked)
			mode := "steer"
			switch scenario {
			case "planning":
				if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
					t.Fatal(err)
				}
			case "pending":
				saveTestProposal(t, s, chat.ID, "# Alternative")
				if err := s.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
					t.Fatal(err)
				}
			case "discarded":
				if _, _, err := s.ControlPlan(ctx, "one", chat.ID, plan.ID, "discard"); err != nil {
					t.Fatal(err)
				}
			case "queue":
				mode = "queue"
			}
			submitTest(t, s, chat.ID, "Another task", mode)
			if j := nextJob(t, s, chat.ID); j.planID != "" || j.plan != (scenario == "planning") {
				t.Fatalf("unexpected plan execution: %+v", j)
			}
		})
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

func TestMissingPlanCannotBeRevivedFromMessageBody(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	key := saveTestProposal(t, s, chat.ID, "# Existing proposal")
	if err := s.DB.ConversationPlan.DeleteOneID(key).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("approved missing plan: %v", err)
	}
	if _, _, err := s.ControlPlan(ctx, "one", chat.ID, key, "discard"); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("discarded missing plan: %v", err)
	}
	if result := submitTest(t, s, chat.ID, "Next task", "queue"); result.TurnID == "" {
		t.Fatal("missing plan blocked the queue")
	}
}

func TestQuestionResumesOnlyTheOriginatingPlan(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).SetComposer([]byte(`{"disablePlanModeOnApproval":false}`)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	chat := ordinaryTest(t, s)
	key := saveTestProposal(t, s, chat.ID, "# Pick a target")
	turn, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return residentPartsStream(
				fixtureToolCall("ask", tool.QuestionTool, `{"questions":[{"id":"target","text":"Which target?"}]}`),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		case 2:
			if !strings.Contains(promptLayerText(call, model.MessageRoleUser), `"question":"Which target?","answer":"mobile"`) {
				t.Error("answer missing from resumed plan")
			}
			return residentPartsStream(
				fixtureToolCall("done", "update_plan", `{"plan":[{"step":"Pick a target","status":"completed"}],"status":"completed","summary":"Picked mobile."}`),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		}
		return residentTextStream("Done."), nil
	}}
	s.Model = fixture
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	paused, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || paused.State != planPaused || paused.TurnID != turn || len(fixture.calls) != 1 {
		t.Fatalf("paused plan %v calls=%d err=%v", paused, len(fixture.calls), err)
	}
	pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending %v %v", pending, err)
	}
	if err := s.Answer(ctx, "one", chat.ID, turn, pending[0].ID, map[string]string{"target": "mobile"}); err != nil {
		t.Fatal(err)
	}
	next := nextJob(t, s, chat.ID)
	if next.turn == turn || next.plan || next.planID != key {
		t.Fatalf("wrong resumed turn %+v", next)
	}
	if err := s.run(ctx, next); err != nil {
		t.Fatal(err)
	}
	completed, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || completed.State != planCompleted || completed.TurnID != next.turn {
		t.Fatalf("completed plan %v %v", completed, err)
	}
}
