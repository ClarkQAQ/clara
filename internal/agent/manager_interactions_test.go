package agent

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/residentevent"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestManagerPlanDecisionAndQueuedRevision(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	call := projectToolFixture(t, s)
	chat := ordinaryTest(t, s)
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	check := func(plan *managedPlan) string {
		t.Helper()
		if plan == nil || !strings.HasPrefix(plan.MessageID, "#") || plan.State != planPending || !plan.BlocksQueue ||
			!slices.Equal(plan.Actions, []string{"approve_plan", "revise_plan", "discard_plan"}) {
			t.Fatalf("missing proposal decision: %+v", plan)
		}
		return plan.MessageID
	}
	projectToolValue[DispatchReceipt](t, call("", map[string]any{"action": "send", "id": chat.ID, "text": "PLAN_TEST"}))
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	event, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var callback DelegationEvent
	if err := json.Unmarshal([]byte(event.Body), &callback); err != nil {
		t.Fatal(err)
	}
	key := check(callback.PendingPlan)
	inspect := func() string {
		view := projectToolValue[managedConversation](t, call("", map[string]any{"action": "inspect", "id": chat.ID}))
		return check(view.PendingPlan)
	}
	if inspect() != key {
		t.Fatal("callback and inspection disagree")
	}
	args := map[string]any{"id": chat.ID, "action": "send", "text": "PLAN_TEST with revised goals"}
	queued := call("queued", args)
	receipt := projectToolValue[DispatchReceipt](t, queued)
	if check(receipt.PendingPlan) != key || receipt.QueueVersion == 0 || receipt.Status != "queued" || receipt.TurnID != "" {
		t.Fatalf("queued send = %s", queued.Content)
	}
	if retry := call("queued", args); retry.Content != queued.Content {
		t.Fatalf("queued retry = %s", retry.Content)
	}
	if result := call("", map[string]any{"id": chat.ID, "action": "change_queue", "queue_action": "steer",
		"queue_version": receipt.QueueVersion, "message_id": receipt.MessageID}); result.IsError {
		t.Fatal(result.Content)
	}
	next := nextJob(t, s, chat.ID)
	if !next.plan || next.planID != "" || len(queueTest(t, s, chat.ID).Messages) != 0 {
		t.Fatalf("queued revision = %+v", next)
	}
	if err := s.run(ctx, next); err != nil {
		t.Fatal(err)
	}
	second := inspect()
	if key == second {
		t.Fatal("revision did not replace the pending proposal")
	}
	args = map[string]any{"id": chat.ID, "action": "revise_plan", "message_id": key, "text": "PLAN_TEST final revision"}
	if stale := call("", args); !stale.IsError {
		t.Fatal("accepted a revision of a superseded proposal")
	}
	args["message_id"] = second
	revision := projectToolValue[DispatchReceipt](t, call("revision", args))
	if retry := projectToolValue[DispatchReceipt](t, call("revision", args)); revision != retry || revision.TurnID == "" {
		t.Fatalf("revision %+v, retry %+v", revision, retry)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	latest := inspect()
	if latest == second || len(queueTest(t, s, chat.ID).Messages) != 0 {
		t.Fatal("revision got stuck behind the pending plan")
	}
	if result := call("", map[string]any{"id": chat.ID, "action": "discard_plan", "message_id": latest}); result.IsError {
		t.Fatal(result.Content)
	}
	if view := projectToolValue[managedConversation](t, call("", map[string]any{"action": "inspect", "id": chat.ID})); view.PendingPlan != nil {
		t.Fatalf("discarded proposal still visible: %+v", view)
	}
}

func TestManagerInspectsAllQuestionCards(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	call := projectToolFixture(t, s)
	chat := ordinaryTest(t, s)
	for i, sync := range []bool{false, true, true} {
		input := submitTest(t, s, chat.ID, "ask "+strconv.Itoa(i), "steer")
		j := nextJob(t, s, chat.ID)
		state := startedContinueFixture(t, s, j)
		batch := &tool.QuestionBatch{ID: input.TurnID, Sync: sync, Questions: []question{
			{ID: "pick", Text: "Which?", Options: []string{"A", "B"}, OptionDescriptions: []string{"first", "second"}, Recommended: "B", ItemID: input.TurnID},
		}}
		if sync {
			state.pauseForQuestions(batch)
		} else if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			return postQuestions(ctx, s.DB, tx, j, batch)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.complete(ctx, j, state); err != nil {
			t.Fatal(err)
		}
	}
	type group struct {
		TurnID       string     `json:"turn_id"`
		Sequence     int64      `json:"sequence"`
		Asynchronous bool       `json:"asynchronous"`
		CanAnswer    bool       `json:"can_answer"`
		Questions    []question `json:"questions"`
	}
	type view struct {
		Pending  []group `json:"pending_questions"`
		Question group   `json:"question"`
	}
	inspect := func() view {
		return projectToolValue[view](t, call("", map[string]any{"action": "inspect", "id": chat.ID, "before": 1}))
	}
	result := inspect()
	if len(result.Pending) != 3 || result.Question.Sequence != result.Pending[1].Sequence {
		t.Fatalf("question groups = %+v", result)
	}
	for i, g := range result.Pending {
		if g.Asynchronous != (i == 0) || g.CanAnswer == g.Asynchronous || g.TurnID == "" || g.Sequence <= 0 || len(g.Questions) != 1 ||
			g.Questions[0].Recommended != "B" || !slices.Equal(g.Questions[0].Options, []string{"A", "B"}) ||
			!slices.Equal(g.Questions[0].OptionDescriptions, []string{"first", "second"}) {
			t.Fatalf("question %d = %+v", i, g)
		}
		answer := call("", map[string]any{"action": "answer", "id": chat.ID, "turn_id": g.TurnID,
			"question_sequence": g.Sequence, "answers": map[string]string{"pick": "B"}})
		if answer.IsError != g.Asynchronous {
			t.Fatalf("answer %d = %s", i, answer.Content)
		}
	}
	if after := inspect(); len(after.Pending) != 1 || after.Question.Sequence != 0 || !after.Pending[0].Asynchronous {
		t.Fatalf("remaining groups = %+v", after)
	}
}

func TestQueuedDelegationsLearnOfLaterProposal(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	call := projectToolFixture(t, s)
	chat := ordinaryTest(t, s)
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "PLAN_TEST", "steer")
	var dispatches []string
	for _, text := range []string{"first", "second"} {
		d := projectToolValue[DispatchReceipt](t, call("", map[string]any{"action": "send", "id": chat.ID, "text": text}))
		dispatches = append(dispatches, d.ID)
		if d.Status != "queued" {
			t.Fatalf("early dispatch = %+v", d)
		}
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	row, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var event DelegationEvent
	if err := json.Unmarshal([]byte(row.Body), &event); err != nil || event.Status != "waiting_for_plan" ||
		event.Read || event.PendingPlan == nil || !strings.HasPrefix(event.PendingPlan.MessageID, "#") {
		t.Fatalf("queue notice = %+v, %v", event, err)
	}
	q := queueTest(t, s, chat.ID)
	if len(q.Messages) != 2 || !slices.Contains(dispatches, event.DispatchID) {
		t.Fatalf("queue changed after notice: %+v", q)
	}
	if result := call("", map[string]any{"action": "discard_plan", "id": chat.ID, "message_id": event.PendingPlan.MessageID}); result.IsError {
		t.Fatal(result.Content)
	}
	for _, dispatch := range dispatches {
		if err := s.promoteQueues(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		if event := callbackTest(t, s, dispatch); !event.Read || event.Status != "completed" {
			t.Fatalf("queued result = %+v", event)
		}
	}
	countTest(t, 3, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
}

func TestManagerRevisionWhenAgentHoldsOnlySlot(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	proposal := saveTestProposal(t, s, chat.ID, "# First draft")
	j, state := supervisorTest(t, s)
	s.QuotaConcurrentTurns = 1
	input := manageInput{ID: chat.ID, Action: "revise_plan", MessageID: proposal, Text: "PLAN_TEST second draft"}
	raw, _ := json.Marshal(input)
	call := model.ToolCall{ID: "revise", Name: "manage_conversations", Input: string(raw)}
	result, err := s.manageTool(j).Run(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	receipt := projectToolValue[DispatchReceipt](t, result)
	if receipt.Status != "queued" || receipt.PendingPlan != nil || receipt.QueueVersion == 0 {
		t.Fatalf("queued revision = %+v", receipt)
	}
	staged := &checkpoint{Staged: []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: call.ID, ToolName: call.Name, Input: call.Input},
	}}}, Effects: map[string]bool{call.ID: true}}
	if err := recoverDispatches(ctx, s.DB.Client, j.turn, staged); err != nil {
		t.Fatalf("recovering a queued revision: %v", err)
	}
	if got := staged.savedToolResult(call.ID).Output; got != (model.ToolResultOutputContentText{Text: result.Content}) {
		t.Fatalf("recovered receipt = %+v, want %s", got, result.Content)
	}
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	next := nextJob(t, s, chat.ID)
	if !next.plan || next.planID != "" {
		t.Fatalf("revision started execution: %+v", next)
	}
	if err := s.run(ctx, next); err != nil {
		t.Fatal(err)
	}
	if event := callbackTest(t, s, receipt.ID); event.PendingPlan == nil || event.PendingPlan.MessageID == proposal {
		t.Fatalf("missing replacement proposal: %+v", event)
	}
	countTest(t, 1, s.DB.Delegation.Query())
}

func TestManagerInspectsBlockedPlanAndResumes(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	call := projectToolFixture(t, s)
	chat := ordinaryTest(t, s)
	saveTestProposal(t, s, chat.ID, "# Implement")
	inspect := func() managedConversation {
		return projectToolValue[managedConversation](t, call("", map[string]any{"action": "inspect", "id": chat.ID}))
	}
	key := inspect().PlanMessageID
	receipt := projectToolValue[DispatchReceipt](t, call("", map[string]any{"action": "approve_plan", "id": chat.ID, "message_id": key}))
	target := nextJob(t, s, chat.ID)
	state := startedContinueFixture(t, s, target)
	state.PlanOutcome, state.PlanSummary = planBlocked, "Waiting for data."
	if _, err := s.complete(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	plan := inspect().Plan
	if plan == nil || plan.State != planBlocked || plan.Summary != state.PlanSummary || plan.TurnID != receipt.TurnID ||
		plan.MessageID != key || !slices.Equal(plan.Actions, []string{"resume_plan", "discard_plan"}) {
		t.Fatalf("blocked plan = %+v", plan)
	}
	callback := callbackTest(t, s, receipt.ID)
	if callback.Plan == nil || callback.Plan.State != planBlocked || callback.Plan.Summary != plan.Summary {
		t.Fatalf("blocked callback = %+v", callback)
	}
	saveTestProposal(t, s, chat.ID, "# New plan")
	view := inspect()
	if view.Plan == nil || len(view.Plan.Actions) != 0 || view.PendingPlan == nil {
		t.Fatalf("pending revision did not take precedence: %+v", view)
	}
	resume := map[string]any{"action": "resume_plan", "id": chat.ID, "message_id": key}
	if result := call("", resume); !result.IsError {
		t.Fatal("resumed a plan with a pending revision")
	}
	if err := s.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	if plan := inspect().PendingPlan; plan == nil || !slices.Equal(plan.Actions, []string{"discard_plan"}) {
		t.Fatalf("disabled plan mode = %+v", plan)
	}
	if result := call("", map[string]any{"action": "discard_plan", "id": chat.ID, "message_id": view.PlanMessageID}); result.IsError {
		t.Fatal(result.Content)
	}
	if result := call("", resume); result.IsError {
		t.Fatal(result.Content)
	}
	if plan := inspect().Plan; plan.State != planRunning || plan.TurnID == receipt.TurnID || len(plan.Actions) != 0 {
		t.Fatalf("resumed plan = %+v", plan)
	}
}
