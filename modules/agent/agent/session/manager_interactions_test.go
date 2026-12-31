package session_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/residentevent"
	sessiontools "clara/internal/selected/agent/agent/session"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
	"clara/pkg/tool/session"
)

func TestManagerPlanDecisionAndQueuedRevision(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	call := agenttest.ProjectToolFixture(t, s)
	chat := agenttest.OrdinaryTest(t, s)
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	check := func(plan *chats.ManagedPlan) string {
		t.Helper()
		if plan == nil || !strings.HasPrefix(plan.MessageID, "#") || plan.State != checkpoint.PlanPending || !plan.BlocksQueue ||
			!slices.Equal(plan.Actions, []string{"approve", "revise", "discard"}) {
			t.Fatalf("missing proposal decision: %+v", plan)
		}
		return plan.MessageID
	}
	agenttest.ProjectToolValue[chats.DispatchReceipt](t, call("", map[string]any{"tool": "clara__session__send", "id": chat.ID, "text": "PLAN_TEST"}))
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	event, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var callback chats.DelegationEvent
	if err := json.Unmarshal([]byte(event.Body), &callback); err != nil {
		t.Fatal(err)
	}
	key := check(callback.PendingPlan)
	inspect := func() string {
		view := agenttest.ProjectToolValue[sessiontools.ManagedConversation](t, call("", map[string]any{"tool": "clara__session__config", "id": chat.ID}))
		return check(view.PendingPlan)
	}
	if inspect() != key {
		t.Fatal("callback and inspection disagree")
	}
	args := map[string]any{"id": chat.ID, "tool": "clara__session__send", "text": "PLAN_TEST with revised goals"}
	queued := call("queued", args)
	receipt := agenttest.ProjectToolValue[chats.DispatchReceipt](t, queued)
	if check(receipt.PendingPlan) != key || receipt.QueueVersion == 0 || receipt.Status != "queued" || receipt.TurnID != "" {
		t.Fatalf("queued send = %s", queued.Content)
	}
	if retry := call("queued", args); retry.Content != queued.Content {
		t.Fatalf("queued retry = %s", retry.Content)
	}
	if result := call("", map[string]any{"id": chat.ID, "tool": "clara__session__queue", "queue_action": "steer",
		"queue_version": receipt.QueueVersion, "message_id": receipt.MessageID}); result.IsError {
		t.Fatal(result.Content)
	}
	next := agenttest.NextJob(t, s, chat.ID)
	if !next.Plan || next.PlanID != "" || len(agenttest.QueueTest(t, s, chat.ID).Messages) != 0 {
		t.Fatalf("queued revision = %+v", next)
	}
	if err := s.Execution.Run(ctx, next); err != nil {
		t.Fatal(err)
	}
	second := inspect()
	if key == second {
		t.Fatal("revision did not replace the pending proposal")
	}
	args = map[string]any{"id": chat.ID, "tool": "clara__session__send", "plan_action": "revise", "message_id": key, "text": "PLAN_TEST final revision"}
	if stale := call("", args); !stale.IsError {
		t.Fatal("accepted a revision of a superseded proposal")
	}
	args["message_id"] = second
	revision := agenttest.ProjectToolValue[chats.DispatchReceipt](t, call("revision", args))
	if retry := agenttest.ProjectToolValue[chats.DispatchReceipt](t, call("revision", args)); revision != retry || revision.TurnID == "" {
		t.Fatalf("revision %+v, retry %+v", revision, retry)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	latest := inspect()
	if latest == second || len(agenttest.QueueTest(t, s, chat.ID).Messages) != 0 {
		t.Fatal("revision got stuck behind the pending plan")
	}
	if result := call("", map[string]any{"id": chat.ID, "tool": "clara__session__send", "plan_action": "discard", "message_id": latest}); result.IsError {
		t.Fatal(result.Content)
	}
	if view := agenttest.ProjectToolValue[sessiontools.ManagedConversation](t, call("", map[string]any{"tool": "clara__session__config", "id": chat.ID})); view.PendingPlan != nil {
		t.Fatalf("discarded proposal still visible: %+v", view)
	}
}

func TestManagerInspectsAllQuestionCards(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	call := agenttest.ProjectToolFixture(t, s)
	chat := agenttest.OrdinaryTest(t, s)
	for i, sync := range []bool{false, true, true} {
		input := agenttest.SubmitTest(t, s, chat.ID, "ask "+strconv.Itoa(i), "steer")
		j := agenttest.NextJob(t, s, chat.ID)
		state := agenttest.StartedContinueFixture(t, s, j)
		batch := &questiontool.Batch{ID: input.TurnID, Sync: sync, Questions: []questiontool.Question{
			{ID: "pick", Text: "Which?", Options: []string{"A", "B"}, OptionDescriptions: []string{"first", "second"}, Recommended: "B", ItemID: input.TurnID},
		}}
		if sync {
			state.PauseForQuestions(batch)
		} else if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			return chats.PostQuestions(ctx, s.DB, tx, j, batch)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Execution.Complete(ctx, j, state); err != nil {
			t.Fatal(err)
		}
	}
	type group struct {
		TurnID       string                  `json:"turn_id"`
		Sequence     int64                   `json:"sequence"`
		Asynchronous bool                    `json:"asynchronous"`
		CanAnswer    bool                    `json:"can_answer"`
		Questions    []questiontool.Question `json:"questions"`
	}
	type view struct {
		Pending  []group `json:"pending_questions"`
		Question group   `json:"question"`
	}
	inspect := func() view {
		return agenttest.ProjectToolValue[view](t, call("", map[string]any{"tool": "clara__session__config", "id": chat.ID, "before": 1}))
	}
	result := inspect()
	if len(result.Pending) != 3 || result.Question.Sequence != result.Pending[1].Sequence {
		t.Fatalf("question groups = %+v", result)
	}
	for i, g := range result.Pending {
		if g.Asynchronous != (i == 0) || !g.CanAnswer || g.TurnID == "" || g.Sequence <= 0 || len(g.Questions) != 1 ||
			g.Questions[0].Recommended != "B" || !slices.Equal(g.Questions[0].Options, []string{"A", "B"}) ||
			!slices.Equal(g.Questions[0].OptionDescriptions, []string{"first", "second"}) {
			t.Fatalf("question %d = %+v", i, g)
		}
		answer := call("", map[string]any{"tool": "clara__session__send", "id": chat.ID, "turn_id": g.TurnID,
			"question_sequence": g.Sequence, "user_input": map[string]string{"pick": "B"}})
		if answer.IsError {
			t.Fatalf("answer %d = %s", i, answer.Content)
		}
	}
	if after := inspect(); len(after.Pending) != 0 || after.Question.Sequence != 0 {
		t.Fatalf("remaining groups = %+v", after)
	}
}

func TestQueuedDelegationsLearnOfLaterProposal(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	call := agenttest.ProjectToolFixture(t, s)
	chat := agenttest.OrdinaryTest(t, s)
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "PLAN_TEST", "steer")
	var dispatches []string
	for _, text := range []string{"first", "second"} {
		d := agenttest.ProjectToolValue[chats.DispatchReceipt](t, call("", map[string]any{"tool": "clara__session__send", "id": chat.ID, "text": text}))
		dispatches = append(dispatches, d.ID)
		if d.Status != "queued" {
			t.Fatalf("early dispatch = %+v", d)
		}
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	row, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var event chats.DelegationEvent
	if err := json.Unmarshal([]byte(row.Body), &event); err != nil || event.Status != "waiting_for_plan" ||
		event.Read || event.PendingPlan == nil || !strings.HasPrefix(event.PendingPlan.MessageID, "#") {
		t.Fatalf("queue notice = %+v, %v", event, err)
	}
	q := agenttest.QueueTest(t, s, chat.ID)
	if len(q.Messages) != 2 || !slices.Contains(dispatches, event.DispatchID) {
		t.Fatalf("queue changed after notice: %+v", q)
	}
	if result := call("", map[string]any{"tool": "clara__session__send", "plan_action": "discard", "id": chat.ID, "message_id": event.PendingPlan.MessageID}); result.IsError {
		t.Fatal(result.Content)
	}
	for _, dispatch := range dispatches {
		if err := s.Conversations.PromoteQueues(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		if event := agenttest.CallbackTest(t, s, dispatch); !event.Read || event.Status != "completed" {
			t.Fatalf("queued result = %+v", event)
		}
	}
	agenttest.CountTest(t, 3, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
}

func TestManagerRevisionWhenAgentHoldsOnlySlot(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	proposal := agenttest.SaveTestProposal(t, s, chat.ID, "# First draft")
	j, state := agenttest.SupervisorTest(t, s)
	s.QuotaConcurrentTurns = 1
	input := session.Input{ID: chat.ID, PlanAction: "revise", MessageID: proposal, Text: "PLAN_TEST second draft"}
	raw, _ := json.Marshal(input)
	call := model.ToolCall{ID: "revise", Name: "clara__session__send", Input: string(raw)}
	result, err := agenttest.KnowledgeFixtureTool(t, s.SessionTools.Tools(j), call.Name).Run(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	receipt := agenttest.ProjectToolValue[chats.DispatchReceipt](t, result)
	if receipt.Status != "queued" || receipt.PendingPlan != nil || receipt.QueueVersion == 0 {
		t.Fatalf("queued revision = %+v", receipt)
	}
	staged := &checkpoint.State{Staged: []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: call.ID, ToolName: call.Name, Input: call.Input},
	}}}, Effects: map[string]bool{call.ID: true}}
	if err := chats.RecoverDispatches(ctx, s.DB.Client, j.Turn, staged); err != nil {
		t.Fatalf("recovering a queued revision: %v", err)
	}
	if got := staged.SavedToolResult(call.ID).Output; got != (model.ToolResultOutputContentText{Text: result.Content}) {
		t.Fatalf("recovered receipt = %+v, want %s", got, result.Content)
	}
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	next := agenttest.NextJob(t, s, chat.ID)
	if !next.Plan || next.PlanID != "" {
		t.Fatalf("revision started execution: %+v", next)
	}
	if err := s.Execution.Run(ctx, next); err != nil {
		t.Fatal(err)
	}
	if event := agenttest.CallbackTest(t, s, receipt.ID); event.PendingPlan == nil || event.PendingPlan.MessageID == proposal {
		t.Fatalf("missing replacement proposal: %+v", event)
	}
	agenttest.CountTest(t, 1, s.DB.Delegation.Query())
}

func TestManagerInspectsBlockedPlanAndResumes(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	call := agenttest.ProjectToolFixture(t, s)
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SaveTestProposal(t, s, chat.ID, "# Implement")
	inspect := func() sessiontools.ManagedConversation {
		return agenttest.ProjectToolValue[sessiontools.ManagedConversation](t, call("", map[string]any{"tool": "clara__session__config", "id": chat.ID}))
	}
	key := inspect().PlanMessageID
	receipt := agenttest.ProjectToolValue[chats.DispatchReceipt](t, call("", map[string]any{"tool": "clara__session__send", "plan_action": "approve", "id": chat.ID, "message_id": key}))
	target := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, target)
	state.PlanOutcome, state.PlanSummary = checkpoint.PlanBlocked, "Waiting for data."
	if _, err := s.Execution.Complete(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	plan := inspect().Plan
	if plan == nil || plan.State != checkpoint.PlanBlocked || plan.Summary != state.PlanSummary || plan.TurnID != receipt.TurnID ||
		plan.MessageID != key || !slices.Equal(plan.Actions, []string{"resume", "discard"}) {
		t.Fatalf("blocked plan = %+v", plan)
	}
	callback := agenttest.CallbackTest(t, s, receipt.ID)
	if callback.Plan == nil || callback.Plan.State != checkpoint.PlanBlocked || callback.Plan.Summary != plan.Summary {
		t.Fatalf("blocked callback = %+v", callback)
	}
	agenttest.SaveTestProposal(t, s, chat.ID, "# New plan")
	view := inspect()
	if view.Plan == nil || len(view.Plan.Actions) != 0 || view.PendingPlan == nil {
		t.Fatalf("pending revision did not take precedence: %+v", view)
	}
	resume := map[string]any{"tool": "clara__session__send", "plan_action": "resume", "id": chat.ID, "message_id": key}
	if result := call("", resume); !result.IsError {
		t.Fatal("resumed a plan with a pending revision")
	}
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	if plan := inspect().PendingPlan; plan == nil || !slices.Equal(plan.Actions, []string{"discard"}) {
		t.Fatalf("disabled plan mode = %+v", plan)
	}
	if result := call("", map[string]any{"tool": "clara__session__send", "plan_action": "discard", "id": chat.ID, "message_id": view.PlanMessageID}); result.IsError {
		t.Fatal(result.Content)
	}
	if result := call("", resume); result.IsError {
		t.Fatal(result.Content)
	}
	if plan := inspect().Plan; plan.State != checkpoint.PlanRunning || plan.TurnID == receipt.TurnID || len(plan.Actions) != 0 {
		t.Fatalf("resumed plan = %+v", plan)
	}
}
