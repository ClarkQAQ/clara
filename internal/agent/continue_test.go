package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	"clara/internal/relay"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestContinueTurnSendsDelegationFollowUp(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	personal, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	chat := ordinaryTest(t, s)
	input := submitTest(t, s, chat.ID, "Finish the delegated work.", "steer")
	j := nextJob(t, s, chat.ID)
	state := startedContinueFixture(t, s, j)
	state.ModelReplayable = new(true)
	const dispatch = "continued-delegation"
	if err := s.DB.Delegation.Create().SetID(dispatch).SetSourceAgentID(personal.ID).SetSourceRunID("source-run").
		SetCallID("call").SetRequestHash("hash").SetTargetID(chat.ID).SetTargetTitle(chat.Title).SetMessageID(input.MessageID).
		SetTurnID(j.turn).SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	finishContinueFixture(t, s, j, state)
	turn, sequence := continueTestTarget(t, s, chat)
	if turn != j.turn || sequence <= 0 {
		t.Fatalf("delegated continuation target = %q/%d", turn, sequence)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	resumed, err := s.DB.Delegation.Get(ctx, dispatch)
	if err != nil || resumed.Status != "pending" || resumed.Result != "" || resumed.TurnID != turn {
		t.Fatalf("delegation was not reopened: %v, %v", resumed, err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.Message.Query().Where(message.ConversationIDEQ(personal.ID), message.RoleEQ("callback")).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("delegation callbacks = %v, %v", rows, err)
	}
	for i, expected := range []string{"failed", "completed"} {
		var callback DelegationEvent
		report, err := s.DB.DelegationReport.Get(ctx, rows[i].Key)
		if err != nil || report.State != []string{"expired", "recorded"}[i] {
			t.Fatalf("report %d = %+v, %v", i, report, err)
		}
		if err := json.Unmarshal([]byte(rows[i].Callback), &callback); err != nil || callback.Status != expected ||
			callback.ReportID != rows[i].Key || callback.DispatchID != dispatch || callback.TurnID != turn || !callback.Read {
			t.Fatalf("callback %d = %+v, %v", i, callback, err)
		}
	}
}

type continueModel struct {
	Demo
	calls int
}

func (m *continueModel) Stream(_ context.Context, call model.Call) (model.StreamResponse, error) {
	m.calls++
	switch m.calls {
	case 1:
		return residentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "write-once", ToolCallName: "write",
				ToolCallInput: `{"path":"continue.txt","content":"once"}`},
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		), nil
	case 2:
		return nil, errors.New("fixture interruption")
	default:
		for _, entry := range call.Prompt {
			for _, content := range entry.Content {
				if result, ok := model.AsMessagePart[model.ToolResultPart](content); ok && result.ToolCallID == "write-once" {
					return residentTextStream("Resumed answer"), nil
				}
			}
		}
		return nil, errors.New("the completed tool result was lost")
	}
}

func TestContinueTurnResumesLegacyCheckpoint(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	input := submitTest(t, s, chat.ID, "Write the file once and finish.", "steer")
	j := nextJob(t, s, chat.ID)
	old := &continueModel{}
	s.Model = old
	state := startedContinueFixture(t, s, j)
	if err := s.stream(ctx, j, state, old); err == nil || old.calls != 2 {
		t.Fatalf("expected a stream error after the tool step, got %v (%d calls)", err, old.calls)
	}
	state.Final, state.ModelReplayable = "Legacy partial reply", nil
	state.ToolBoundary = nil
	finishContinueFixture(t, s, j, state)
	turn, sequence := continueTestTarget(t, s, chat)
	if turn != input.TurnID || sequence <= 0 {
		t.Fatalf("resume target = %q/%d", turn, sequence)
	}
	if _, err := s.Regenerate(ctx, "one", chat.ID, turn, "", nil, nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("legacy client could regenerate a resumable turn: %v", err)
	}
	next := submitTest(t, s, chat.ID, "Later queued message", "queue")
	if offered, _ := continueTestTarget(t, s, chat); offered != "" {
		t.Fatalf("continuation offered behind a queued message: %q", offered)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); !errors.Is(err, ErrStaleContinue) {
		t.Fatalf("older page continued ahead of a queued message: %v", err)
	}
	if err := s.DB.Submission.Update().Where(submission.KeyEQ(next.MessageID)).SetStatus(submission.StatusRemoved).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence+1, nil); !errors.Is(err, ErrStaleContinue) {
		t.Fatalf("wrong failure sequence accepted: %v", err)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, &ModelSelection{RuntimeMode: core.Swarm}); err != nil {
		t.Fatal(err)
	}
	if resumed := nextJob(t, s, chat.ID); resumed.runtimeMode != core.Swarm {
		t.Fatalf("continued in %q instead of Swarm", resumed.runtimeMode)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("continued twice: %v", err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, turn)
	if err != nil || current.State != run.StateCompleted || current.Error != "" || old.calls != 3 {
		t.Fatalf("unexpected resumed run: %v, calls=%d, error=%v", current, old.calls, err)
	}
	body, err := s.Blobs.Read(ctx, "one", "/continue.txt")
	if err != nil || string(body) != "once" {
		t.Fatalf("completed tool ran again: %q, %v", body, err)
	}
	reply, err := s.DB.Message.Query().Where(message.KeyEQ(answerMessageKey(turn))).Only(ctx)
	if err != nil || reply.Body != "Resumed answer" {
		t.Fatalf("unexpected resumed reply: %v, %v", reply, err)
	}
	countTest(t, 1, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID)))
	countTest(t, 1, s.DB.TurnInput.Query().Where(turninput.TurnIDEQ(turn), turninput.DeliveredEQ(true)))
	countTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("tool.result")))
	countTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("progress"), event.BodyEQ("Legacy partial reply")))
}

func TestContinueTurnRejectsStaleOrUnsafeCheckpoint(t *testing.T) {
	for _, name := range []string{"context changed", "unsafe stream", "terminal delegation"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			chat := ordinaryTest(t, s)
			input := submitTest(t, s, chat.ID, "Continue me.", "steer")
			j := nextJob(t, s, chat.ID)
			state := startedContinueFixture(t, s, j)
			state.ModelReplayable = new(name != "unsafe stream")
			state.ToolBoundary = new(true)
			state.RecoveryBlocked = name == "unsafe stream"
			finishContinueFixture(t, s, j, state)
			failed, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindEQ("state"), event.BodyEQ("failed")).OnlyID(ctx)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "context changed":
				if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
					return replaceAgentHistory(ctx, tx, chat.ID, state.ContextVersion, []model.Message{model.NewUserMessage("new context")})
				}); err != nil {
					t.Fatal(err)
				}
			case "terminal delegation":
				personal, err := s.Clara.Ensure(ctx, "one")
				if err != nil {
					t.Fatal(err)
				}
				if err := s.DB.Delegation.Create().SetID("delegation").SetSourceAgentID(personal.ID).SetSourceRunID("source-run").
					SetCallID("call").SetRequestHash("hash").SetTargetID(chat.ID).SetTargetTitle(chat.Title).SetMessageID(input.MessageID).
					SetTurnID(j.turn).SetStatus("failed").SetResult("{}").SetCreatedAt(1).SetFinishedAt(2).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			turn, sequence := continueTestTarget(t, s, chat)
			if turn != "" || sequence != 0 {
				t.Fatalf("unsafe resume target = %q/%d", turn, sequence)
			}
			if err := s.ContinueTurn(ctx, "one", chat.ID, j.turn, failed, nil); !errors.Is(err, ErrStaleContinue) {
				t.Fatalf("unsafe continuation accepted: %v", err)
			}
		})
	}
}

func TestOrdinaryRecoveryDoesNotReplayUnfinishedProviderTool(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	input := submitTest(t, s, chat.ID, "Check the resource.", "steer")
	s.Model = &capturedPromptModel{reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
		return residentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "provider-tool", ToolCallName: "provider_action", ProviderExecuted: true},
			model.StreamPart{Type: model.StreamPartTypeError, Error: errors.New("provider interrupted")},
		), nil
	}}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, input.TurnID)
	if err != nil || current.State != run.StateFailed {
		t.Fatalf("provider break: %v, %v", current, err)
	}
	var saved checkpoint
	if err := json.Unmarshal(current.Checkpoint, &saved); err != nil || !saved.RecoveryBlocked {
		t.Fatalf("provider operation was not recorded: %v, %v", saved.RecoveryBlocked, err)
	}
	if turn, _ := continueTestTarget(t, s, chat); turn != "" {
		t.Fatalf("unfinished provider operation would be replayed: %q", turn)
	}
	if _, err := s.Regenerate(ctx, "one", chat.ID, input.TurnID, "", nil, nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("unfinished provider operation could be regenerated: %v", err)
	}
}

func TestOrdinaryRecoveryIgnoresToolsFromEarlierTurns(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "Earlier input.", "steer")
	j := nextJob(t, s, chat.ID)
	state := startedContinueFixture(t, s, j)
	state.History = append(state.History,
		model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ToolCallPart{ToolCallID: "earlier", ToolName: "read", Input: "{}"},
		}},
		model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: "earlier", Output: model.ToolResultOutputContentText{Text: "Earlier result."}},
		}},
	)
	if err := s.finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}

	input := submitTest(t, s, chat.ID, "Latest input.", "steer")
	j = nextJob(t, s, chat.ID)
	state = startedContinueFixture(t, s, j)
	state.ModelReplayable = new(true)
	finishContinueFixture(t, s, j, state)
	if turn, _ := continueTestTarget(t, s, chat); turn != "" {
		t.Fatalf("earlier tool blocked regenerating %q", turn)
	}
	if replacement, err := s.Regenerate(ctx, "one", chat.ID, input.TurnID, "", nil, nil); err != nil || replacement == input.TurnID {
		t.Fatalf("regenerate without a current tool call = %q, %v", replacement, err)
	}
}

func TestContinueTrackedPlanWithoutNewInput(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	planID := saveTestProposal(t, s, chat.ID, "# Tracked plan")
	if _, err := s.ApprovePlan(ctx, "one", chat.ID, planID, nil); err != nil {
		t.Fatal(err)
	}
	first := nextJob(t, s, chat.ID)
	state := startedContinueFixture(t, s, first)
	if err := s.finish(ctx, first, state, "stopped", ""); err != nil {
		t.Fatal(err)
	}
	_, resumed, err := s.ControlPlan(ctx, "one", chat.ID, planID, "resume")
	if err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, chat.ID)
	state, err = s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	state.ToolBoundary = new(true)
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(ctx, "one", chat.ID, false, j.turn); err != nil {
		t.Fatal(err)
	}
	turn, sequence := continueTestTarget(t, s, chat)
	if turn != resumed || sequence == 0 {
		t.Fatalf("tracked plan continuation = %s/%d, want %s", turn, sequence, resumed)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	if next := nextJob(t, s, chat.ID); next.turn != turn || next.planID != planID {
		t.Fatalf("tracked plan started a different turn: %+v", next)
	}
}

func startedContinueFixture(t *testing.T, s *Service, j job) *checkpoint {
	t.Helper()
	state, err := s.begin(t.Context(), j)
	if err != nil || state == nil {
		t.Fatalf("begin = %v, %v", state, err)
	}
	if inputs, err := s.receive(t.Context(), j, state); err != nil || len(inputs) != 1 {
		t.Fatalf("receive = %v, %v", inputs, err)
	}
	return state
}

func finishContinueFixture(t *testing.T, s *Service, j job, state *checkpoint) {
	t.Helper()
	detail := formatRunFailure(j.turn, relay.Failure{Code: "upstream_stream_interrupted", Message: "Fixture stream interruption", HTTPStatus: 502})
	if err := s.finish(t.Context(), j, state, "failed", detail); err != nil {
		t.Fatal(err)
	}
}

func continueTestTarget(t *testing.T, s *Service, chat *ent.Conversation) (string, int64) {
	t.Helper()
	var turn string
	var sequence int64
	if err := s.DB.Read(t.Context(), func(tx *ent.Tx) error {
		current, err := tx.Conversation.Get(t.Context(), chat.ID)
		if err != nil {
			return err
		}
		turn, sequence, err = ContinueTarget(t.Context(), tx, current)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return turn, sequence
}
