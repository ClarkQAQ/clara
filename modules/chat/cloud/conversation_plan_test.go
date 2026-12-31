package conversation_test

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
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/model"
	plantool "clara/pkg/tool/plan"
	questiontool "clara/pkg/tool/question"
)

func TestCloudPlanTimeAcrossRunsAndWorkerRecovery(t *testing.T) {
	s := agenttest.New(t)
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		chat := agenttest.OrdinaryTest(t, s)
		key := agenttest.SaveTestProposal(t, s, chat.ID, "# Verify")
		check := func(want int64, running bool) {
			t.Helper()
			p, err := s.DB.ConversationPlan.Get(ctx, key)
			if err != nil || p.DurationMs == nil || *p.DurationMs != want || (p.RunningSince != 0) != running {
				t.Fatalf("expected %d ms, running=%v, got %+v, %v", want, running, p, err)
			}
		}
		if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, key, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		check(0, false)
		j := agenttest.NextJob(t, s, chat.ID)
		state := agenttest.StartedContinueFixture(t, s, j)
		time.Sleep(1500 * time.Millisecond)
		if err := s.Checkpoint.Save(ctx, j, state); err != nil {
			t.Fatal(err)
		}
		check(1500, true)
		time.Sleep(time.Hour)
		state, err := s.Execution.Begin(ctx, j)
		if err != nil || state == nil {
			t.Fatalf("resume checkpoint: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
		if err := s.Execution.Finish(ctx, j, state, "stopped", ""); err != nil {
			t.Fatal(err)
		}
		check(2000, false)
		time.Sleep(time.Hour)
		if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, key, "resume"); err != nil {
			t.Fatal(err)
		}
		check(2000, false)
		j = agenttest.NextJob(t, s, chat.ID)
		state, err = s.Execution.Begin(ctx, j)
		if err != nil || state == nil {
			t.Fatalf("resume plan: %v", err)
		}
		time.Sleep(3 * time.Second)
		state.PlanOutcome, state.Final = checkpoint.PlanCompleted, "Verified."
		if err := s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		check(5000, false)
	})
}

func TestCloudPlanDefaultAndExplicitOverride(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	before := agenttest.OrdinaryTest(t, s)
	if before.PlanMode {
		t.Fatal("saved account preference did not disable the default")
	}
	if _, err := s.DB.AccountPreference.Delete().Where(accountpreference.AccountIDEQ("one")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	created := agenttest.OrdinaryTest(t, s)
	if !created.PlanMode {
		t.Fatal("an account without a preference should start in Plan Mode")
	}
	chat, err := s.Conversations.CreateConversationWithFallback(ctx, "one", "", "", false, "", "override", true, nil, chats.ConversationCreationOptions{PlanMode: new(false)})
	if err != nil || chat.PlanMode {
		t.Fatalf("temporary mode override = %+v, %v", chat, err)
	}
	if _, err := s.Conversations.CreateConversationWithFallback(ctx, "one", "", "", false, "", "override", true, nil, chats.ConversationCreationOptions{PlanMode: new(true)}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("changed idempotency input = %v", err)
	}
	previous, err := s.Conversations.Get(ctx, "one", before.ID)
	if err != nil || previous.PlanMode {
		t.Fatalf("existing conversation mode changed = %+v, %v", previous, err)
	}
}

func TestApprovedPlanContinuesInTheSameTurnUntilVerified(t *testing.T) {
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	chat := agenttest.OrdinaryTest(t, s)
	key := agenttest.SaveTestProposal(t, s, chat.ID, "# Verified delivery")
	pending := agenttest.SubmitTest(t, s, chat.ID, "Next task", "queue")
	if pending.TurnID != "" {
		t.Fatalf("new task started while approval was pending: %+v", pending)
	}
	turn, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.Conversations.Get(ctx, "one", chat.ID)
	if err != nil || fresh.PlanMode {
		t.Fatalf("approval did not exit plan mode: %v", err)
	}
	update := func(id, input string) model.StreamResponse {
		return agenttest.ResidentPartsStream(
			agenttest.FixtureToolCall(id, "clara__plan__update", input),
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		)
	}
	fixture := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		text := agenttest.PromptLayerText(call, model.MessageRoleUser)
		if strings.Count(text, "Verified delivery") != 1 {
			t.Error("approved plan is missing or duplicated in execution context")
		}
		switch step {
		case 1:
			return update("progress", `{"plan":[{"step":"Verify delivery","status":"in_progress"}]}`), nil
		case 2:
			if !strings.Contains(text, `"step":"Verify delivery","status":"in_progress"`) {
				t.Error("missing checklist after the first progress update")
			}
			return agenttest.ResidentTextStream("Verification is in progress."), nil
		case 3:
			return update("verified", `{"plan":[{"step":"Verify delivery","status":"completed"}],"outcome":"completed","summary":"Checked the delivered fixture."}`), nil
		default:
			return agenttest.ResidentTextStream("Delivery verified."), nil
		}
	}}
	s.Model = fixture
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	plan, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || plan.State != checkpoint.PlanCompleted || plan.TurnID != turn || plan.Summary != "Checked the delivered fixture." {
		t.Fatalf("finished plan = %+v, %v", plan, err)
	}
	agenttest.CountTest(t, 2, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID)))
	if len(fixture.Calls) != 4 {
		t.Fatalf("expected progress, early answer, verification, and final response, got %d model calls", len(fixture.Calls))
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	follow := agenttest.NextJob(t, s, chat.ID)
	if !follow.Plan || follow.PlanID != "" || follow.Turn == turn {
		t.Fatalf("queued task inherited the approved execution: %+v", follow)
	}
}

func TestCloudPlanPauseReviseDiscardAndResume(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	if err := s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).
		SetComposer([]byte(`{"disablePlanModeOnApproval":false}`)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	chat := agenttest.OrdinaryTest(t, s)
	first := agenttest.SaveTestProposal(t, s, chat.ID, "# First")
	turn, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, first, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fresh, err := s.Conversations.Get(ctx, "one", chat.ID); err != nil || !fresh.PlanMode || agenttest.NextJob(t, s, chat.ID).Plan {
		t.Fatalf("expected execution with plan mode preserved for follow-ups: %v", err)
	}
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	finished, err := s.DB.Run.Get(ctx, turn)
	if err != nil || finished.State != run.StateStopped {
		t.Fatalf("plan turn was not stopped by the toggle: %+v, %v", finished, err)
	}
	if queue := agenttest.QueueTest(t, s, chat.ID); len(queue.Messages) != 0 {
		t.Fatalf("approval was requeued as an ordinary message: %+v", queue.Messages)
	}
	if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, first, "propose"); !errors.Is(err, host.ErrStalePlan) {
		t.Fatalf("disabled Plan Mode allowed proposing: %v", err)
	}
	second := agenttest.SaveTestProposal(t, s, chat.ID, "# Second")
	approved, pending, err := chats.ReadPlans(ctx, s.DB.Client, chat)
	if err != nil || approved.ID != first || approved.State != checkpoint.PlanPaused || pending.ID != second {
		t.Fatalf("found approved=%+v, pending=%+v, err=%v", approved, pending, err)
	}
	if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, first, "resume"); !errors.Is(err, host.ErrStalePlan) {
		t.Fatalf("pending revision should prevent resuming: %v", err)
	}
	if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, second, "discard"); err != nil {
		t.Fatal(err)
	}
	approved, resumed, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, first, "resume")
	if err != nil || approved.State != checkpoint.PlanRunning || resumed == "" || resumed == turn {
		t.Fatalf("resume = %+v, %q, %v", approved, resumed, err)
	}
	follow := agenttest.NextJob(t, s, chat.ID)
	if follow.Plan || follow.PlanID != first {
		t.Fatalf("resumed job = %+v", follow)
	}
}

func TestCloudPlanResumesAfterQueuedPause(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	s.Model = demo.Fixture{}
	proposal, err := s.Conversations.Send(ctx, "one", chat.ID, "PLAN_TEST", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	key := chatlog.AnswerMessageKey(proposal)
	first := agenttest.SubmitTest(t, s, chat.ID, "Next task", "queue")
	second := agenttest.SubmitTest(t, s, chat.ID, "Later task", "queue")
	turn, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		queued, err := s.DB.Run.Get(ctx, turn)
		if err != nil || queued.State != run.StateQueued {
			t.Fatalf("turn before pause = %+v, %v", queued, err)
		}
		if err := s.Conversations.Stop(ctx, "one", chat.ID, true, turn); err != nil {
			t.Fatal(err)
		}
		stopped, err := s.DB.Run.Get(ctx, turn)
		if err != nil || stopped.State != run.StateStopped || len(stopped.Checkpoint) != 0 {
			t.Fatalf("queued turn after pause = %+v, %v", stopped, err)
		}
		plan, resumed, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, key, "resume")
		if err != nil || plan.State != checkpoint.PlanRunning || resumed == "" || resumed == turn {
			t.Fatalf("resume = %+v, %q, %v", plan, resumed, err)
		}
		turn = resumed
	}
	if _, repeated, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, key, "resume"); err != nil || repeated != turn {
		t.Fatalf("repeated resume = %q, %v, want %q", repeated, err, turn)
	}
	if queue := agenttest.QueueTest(t, s, chat.ID); queue.Paused || len(queue.Messages) != 2 ||
		queue.Messages[0].ID != first.MessageID || queue.Messages[1].ID != second.MessageID {
		t.Fatalf("queue after resuming = %+v", queue)
	}
	fixture := &agenttest.CapturedPromptModel{}
	s.Model = fixture
	j := agenttest.NextJob(t, s, chat.ID)
	// Start separately so run must reload the checkpoint before the first model call.
	if state, err := s.Execution.Begin(ctx, j); err != nil || state == nil {
		t.Fatalf("begin resumed turn = %+v, %v", state, err)
	}
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Calls) == 0 {
		t.Fatal("resumed turn never reached the model")
	}
	input := agenttest.PromptLayerText(fixture.Calls[0], model.MessageRoleUser)
	agenttest.RequirePromptText(t, input, "# Add a health check")
	if got := strings.Count(input, "Continue executing the approved plan."); got != 1 {
		t.Fatalf("resume instructions in first model call = %d, want 1", got)
	}
	plan, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || plan.State != checkpoint.PlanCompleted || plan.TurnID != turn || plan.Summary != "Verified the demo plan." {
		t.Fatalf("finished plan = %+v, %v", plan, err)
	}
	agenttest.CountTest(t, 2, s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.RoleEQ("user")))
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	if follow := agenttest.NextJob(t, s, chat.ID); !follow.Plan || follow.PlanID != "" || follow.Turn == turn {
		t.Fatalf("queued task inherited the resumed plan: %+v", follow)
	}
}

func interruptTestPlan(t *testing.T, s *agent.Service, conversation, status string) *ent.ConversationPlan {
	t.Helper()
	ctx := t.Context()
	key := agenttest.SaveTestProposal(t, s, conversation, "# Install on device")
	turn, err := s.Conversations.ApprovePlan(ctx, "one", conversation, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, conversation)
	state := agenttest.StartedContinueFixture(t, s, j)
	update := plantool.Update{Steps: []plantool.Step{
		{Step: "Prepare package", Status: "completed"},
		{Step: "Check device", Status: "in_progress"},
	}}
	if status == checkpoint.PlanBlocked {
		update.Outcome, update.Summary = checkpoint.PlanBlocked, "Device offline"
	}
	if err := s.Conversations.UpdateTrackedPlan(ctx, j, state, update); err != nil {
		t.Fatal(err)
	}
	if status == checkpoint.PlanBlocked {
		err = s.Execution.Finish(ctx, j, state, "completed", "")
	} else {
		err = s.Conversations.Stop(ctx, "one", conversation, false, turn)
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
	for _, status := range []string{checkpoint.PlanPaused, checkpoint.PlanBlocked} {
		t.Run(status, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := t.Context()
			chat := agenttest.OrdinaryTest(t, s)
			previous := interruptTestPlan(t, s, chat.ID, status)
			result := agenttest.SubmitTest(t, s, chat.ID, "Device is back", "steer")
			resumed := agenttest.NextJob(t, s, chat.ID)
			if resumed.PlanID != previous.ID || resumed.Plan || resumed.Turn == previous.TurnID || resumed.Turn != result.TurnID {
				t.Fatalf("resumed job = %+v", resumed)
			}
			plan, err := s.DB.ConversationPlan.Get(ctx, previous.ID)
			if err != nil || plan.State != checkpoint.PlanRunning || plan.TurnID != resumed.Turn || plan.Summary != "" {
				t.Fatalf("resumed plan = %+v, %v", plan, err)
			}
			agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(resumed.Turn), event.KindEQ("plan.changed")))
			fixture := &agenttest.CapturedPromptModel{}
			s.Model = fixture
			if err := s.Execution.Run(ctx, resumed); err != nil {
				t.Fatal(err)
			}
			input := agenttest.PromptLayerText(fixture.Calls[0], model.MessageRoleUser)
			agenttest.RequirePromptText(t, input, "# Install on device", "Prepare package", "Check device", "Continue executing the approved plan.", "Device is back")
			agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.TurnIDEQ(resumed.Turn), message.RoleEQ("user")))
			plan, err = s.DB.ConversationPlan.Get(ctx, previous.ID)
			if err != nil || plan.State != checkpoint.PlanCompleted || plan.TurnID != resumed.Turn {
				t.Fatalf("finished plan = %+v, %v", plan, err)
			}
			agenttest.SubmitTest(t, s, chat.ID, "Unrelated task", "steer")
			if agenttest.NextJob(t, s, chat.ID).PlanID != "" {
				t.Fatal("completed plan resumed")
			}
		})
	}
}

func TestPlanResumeWithPausedQueue(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	plan := interruptTestPlan(t, s, chat.ID, checkpoint.PlanPaused)
	queued := agenttest.SubmitTest(t, s, chat.ID, "Later", "queue")
	if err := s.Blobs.Write(ctx, "one", "/log.txt", []byte("online"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	in := chats.SubmitInput{Paths: []string{"/log.txt"}, RequestID: "attachment"}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, in); !errors.Is(err, chats.ErrQueuePaused) {
		t.Fatalf("missing queue confirmation = %v", err)
	}
	if current, err := s.DB.ConversationPlan.Get(ctx, plan.ID); err != nil || current.State != checkpoint.PlanPaused || current.TurnID != plan.TurnID {
		t.Fatalf("rejected submission changed plan = %+v, %v", current, err)
	}
	in.QueueAction, in.QueueVersion = "keep", agenttest.QueueTest(t, s, chat.ID).Version
	first, err := s.Conversations.Submit(ctx, "one", chat.ID, in)
	if err != nil || agenttest.NextJob(t, s, chat.ID).PlanID != plan.ID {
		t.Fatalf("attachment did not resume plan: %+v, %v", first, err)
	}
	if q := agenttest.QueueTest(t, s, chat.ID); q.Paused || len(q.Messages) != 1 || q.Messages[0].ID != queued.MessageID {
		t.Fatalf("kept queue = %+v", q)
	}
	agenttest.StartedContinueFixture(t, s, agenttest.NextJob(t, s, chat.ID))
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, first.TurnID); err != nil {
		t.Fatal(err)
	}
	if retry, err := s.Conversations.Submit(ctx, "one", chat.ID, in); err != nil || retry.TurnID != first.TurnID {
		t.Fatalf("retried submission = %+v, %v", retry, err)
	}
	agenttest.CountTest(t, 0, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID), runevents.ActiveRunState()))
	_, err = s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "Progress?", ReplyTo: plan.ID,
		QueueAction: "clear", QueueVersion: agenttest.QueueTest(t, s, chat.ID).Version})
	if err != nil || agenttest.NextJob(t, s, chat.ID).PlanID != plan.ID {
		t.Fatalf("quoted question did not resume plan: %v", err)
	}
	if q := agenttest.QueueTest(t, s, chat.ID); q.Paused || len(q.Messages) != 0 {
		t.Fatalf("cleared queue = %+v", q)
	}
}

func TestMessagesThatLeaveApprovedPlanInactive(t *testing.T) {
	for _, scenario := range []string{"planning", "pending", "discarded", "queue"} {
		t.Run(scenario, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := t.Context()
			chat := agenttest.OrdinaryTest(t, s)
			plan := interruptTestPlan(t, s, chat.ID, checkpoint.PlanBlocked)
			mode := "steer"
			switch scenario {
			case "planning":
				if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
					t.Fatal(err)
				}
			case "pending":
				agenttest.SaveTestProposal(t, s, chat.ID, "# Alternative")
				if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
					t.Fatal(err)
				}
			case "discarded":
				if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, plan.ID, "discard"); err != nil {
					t.Fatal(err)
				}
			case "queue":
				mode = "queue"
			}
			agenttest.SubmitTest(t, s, chat.ID, "Another task", mode)
			if j := agenttest.NextJob(t, s, chat.ID); j.PlanID != "" || j.Plan != (scenario == "planning") {
				t.Fatalf("unexpected plan execution: %+v", j)
			}
		})
	}
}

func TestTemporaryConversationPlanIsDiscardedWithConversation(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "", "")
	if err != nil {
		t.Fatal(err)
	}
	key := agenttest.SaveTestProposal(t, s, chat.ID, "# Temporary")
	if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, key, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.DiscardTemporaryConversation(ctx, "one", chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ConversationPlan.Get(ctx, key); !ent.IsNotFound(err) {
		t.Fatalf("temporary plan was retained: %v", err)
	}
}

func TestMissingPlanCannotBeRevivedFromMessageBody(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	key := agenttest.SaveTestProposal(t, s, chat.ID, "# Existing proposal")
	if err := s.DB.ConversationPlan.DeleteOneID(key).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, key, nil); !errors.Is(err, host.ErrStalePlan) {
		t.Fatalf("approved missing plan: %v", err)
	}
	if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, key, "discard"); !errors.Is(err, host.ErrStalePlan) {
		t.Fatalf("discarded missing plan: %v", err)
	}
	if result := agenttest.SubmitTest(t, s, chat.ID, "Next task", "queue"); result.TurnID == "" {
		t.Fatal("missing plan blocked the queue")
	}
}

func TestQuestionResumesOnlyTheOriginatingPlan(t *testing.T) {
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).SetComposer([]byte(`{"disablePlanModeOnApproval":false}`)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	chat := agenttest.OrdinaryTest(t, s)
	key := agenttest.SaveTestProposal(t, s, chat.ID, "# Pick a target")
	turn, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("ask", questiontool.Ask, `{"questions":[{"id":"target","text":"Which target?"}]}`),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		case 2:
			if !strings.Contains(agenttest.PromptLayerText(call, model.MessageRoleUser), `"question":"Which target?","answer":"mobile"`) {
				t.Error("answer missing from resumed plan")
			}
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("done", "clara__plan__update", `{"plan":[{"step":"Pick a target","status":"completed"}],"outcome":"completed","summary":"Picked mobile."}`),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		}
		return agenttest.ResidentTextStream("Done."), nil
	}}
	s.Model = fixture
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	paused, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || paused.State != checkpoint.PlanPaused || paused.TurnID != turn || len(fixture.Calls) != 1 {
		t.Fatalf("paused plan %v calls=%d err=%v", paused, len(fixture.Calls), err)
	}
	pending, err := agenttest.PendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending %v %v", pending, err)
	}
	if err := s.Conversations.Answer(ctx, "one", chat.ID, turn, pending[0].ID, map[string]string{"target": "mobile"}); err != nil {
		t.Fatal(err)
	}
	next := agenttest.NextJob(t, s, chat.ID)
	if next.Turn == turn || next.Plan || next.PlanID != key {
		t.Fatalf("wrong resumed turn %+v", next)
	}
	if err := s.Execution.Run(ctx, next); err != nil {
		t.Fatal(err)
	}
	completed, err := s.DB.ConversationPlan.Get(ctx, key)
	if err != nil || completed.State != checkpoint.PlanCompleted || completed.TurnID != next.Turn {
		t.Fatalf("completed plan %v %v", completed, err)
	}
}
