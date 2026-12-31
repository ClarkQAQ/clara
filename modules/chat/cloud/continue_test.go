package conversation_test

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
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestContinueTurnSendsDelegationFollowUp(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	personal, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	chat := agenttest.OrdinaryTest(t, s)
	input := agenttest.SubmitTest(t, s, chat.ID, "Finish the delegated work.", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, j)
	state.ModelReplayable = new(true)
	const dispatch = "continued-delegation"
	if err := s.DB.Delegation.Create().SetID(dispatch).SetSourceAgentID(personal.ID).SetSourceRunID("source-run").
		SetCallID("call").SetRequestHash("hash").SetTargetID(chat.ID).SetTargetTitle(chat.Title).SetMessageID(input.MessageID).
		SetTurnID(j.Turn).SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.FinishContinueFixture(t, s, j, state)
	turn, sequence := agenttest.ContinueTestTarget(t, s, chat)
	if turn != j.Turn || sequence <= 0 {
		t.Fatalf("delegated continuation target = %q/%d", turn, sequence)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	resumed, err := s.DB.Delegation.Get(ctx, dispatch)
	if err != nil || resumed.Status != "pending" || resumed.Result != "" || resumed.TurnID != turn {
		t.Fatalf("delegation was not reopened: %v, %v", resumed, err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.Message.Query().Where(message.ConversationIDEQ(personal.ID), message.RoleEQ("callback")).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("delegation callbacks = %v, %v", rows, err)
	}
	for i, expected := range []string{"failed", "completed"} {
		var callback chats.DelegationEvent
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
	demo.Fixture
	calls int
}

func (m *continueModel) Stream(_ context.Context, call model.Call) (model.StreamResponse, error) {
	m.calls++
	switch m.calls {
	case 1:
		return agenttest.ResidentPartsStream(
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
					return agenttest.ResidentTextStream("Resumed answer"), nil
				}
			}
		}
		return nil, errors.New("the completed tool result was lost")
	}
}

func TestContinueTurnResumesLegacyCheckpoint(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	input := agenttest.SubmitTest(t, s, chat.ID, "Write the file once and finish.", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	old := &continueModel{}
	s.Model = old
	state := agenttest.StartedContinueFixture(t, s, j)
	if err := s.Execution.Stream(ctx, j, state, old); err == nil || old.calls != 2 {
		t.Fatalf("expected a stream error after the tool step, got %v (%d calls)", err, old.calls)
	}
	state.Final, state.ModelReplayable = "Legacy partial reply", nil
	state.ToolBoundary = nil
	agenttest.FinishContinueFixture(t, s, j, state)
	turn, sequence := agenttest.ContinueTestTarget(t, s, chat)
	if turn != input.TurnID || sequence <= 0 {
		t.Fatalf("resume target = %q/%d", turn, sequence)
	}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, turn, "", nil, nil); !errors.Is(err, chats.ErrStaleRetry) {
		t.Fatalf("legacy client could regenerate a resumable turn: %v", err)
	}
	next := agenttest.SubmitTest(t, s, chat.ID, "Later queued message", "queue")
	if offered, _ := agenttest.ContinueTestTarget(t, s, chat); offered != "" {
		t.Fatalf("continuation offered behind a queued message: %q", offered)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); !errors.Is(err, chats.ErrStaleContinue) {
		t.Fatalf("older page continued ahead of a queued message: %v", err)
	}
	if err := s.DB.Submission.Update().Where(submission.KeyEQ(next.MessageID)).SetStatus(submission.StatusRemoved).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence+1, nil); !errors.Is(err, chats.ErrStaleContinue) {
		t.Fatalf("wrong failure sequence accepted: %v", err)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, &composer.ModelSelection{RuntimeMode: core.Swarm}); err != nil {
		t.Fatal(err)
	}
	if resumed := agenttest.NextJob(t, s, chat.ID); resumed.RuntimeMode != core.Swarm {
		t.Fatalf("continued in %q instead of Swarm", resumed.RuntimeMode)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); !errors.Is(err, host.ErrBusy) {
		t.Fatalf("continued twice: %v", err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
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
	reply, err := s.DB.Message.Query().Where(message.KeyEQ(chatlog.AnswerMessageKey(turn))).Only(ctx)
	if err != nil || reply.Body != "Resumed answer" {
		t.Fatalf("unexpected resumed reply: %v, %v", reply, err)
	}
	agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID)))
	agenttest.CountTest(t, 1, s.DB.TurnInput.Query().Where(turninput.TurnIDEQ(turn), turninput.DeliveredEQ(true)))
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("tool.result")))
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("progress"), event.BodyEQ("Legacy partial reply")))
}

func TestContinueTurnRejectsStaleOrUnsafeCheckpoint(t *testing.T) {
	for _, name := range []string{"context changed", "unsafe stream", "terminal delegation"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			chat := agenttest.OrdinaryTest(t, s)
			input := agenttest.SubmitTest(t, s, chat.ID, "Continue me.", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			state := agenttest.StartedContinueFixture(t, s, j)
			state.ModelReplayable = new(name != "unsafe stream")
			state.ToolBoundary = new(true)
			state.RecoveryBlocked = name == "unsafe stream"
			agenttest.FinishContinueFixture(t, s, j, state)
			failed, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("state"), event.BodyEQ("failed")).OnlyID(ctx)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "context changed":
				if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
					return chatlog.ReplaceAgentHistory(ctx, tx, chat.ID, state.ContextVersion, []model.Message{model.NewUserMessage("new context")})
				}); err != nil {
					t.Fatal(err)
				}
			case "terminal delegation":
				personal, err := s.Conversations.Ensure(ctx, "one")
				if err != nil {
					t.Fatal(err)
				}
				if err := s.DB.Delegation.Create().SetID("delegation").SetSourceAgentID(personal.ID).SetSourceRunID("source-run").
					SetCallID("call").SetRequestHash("hash").SetTargetID(chat.ID).SetTargetTitle(chat.Title).SetMessageID(input.MessageID).
					SetTurnID(j.Turn).SetStatus("failed").SetResult("{}").SetCreatedAt(1).SetFinishedAt(2).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			turn, sequence := agenttest.ContinueTestTarget(t, s, chat)
			if turn != "" || sequence != 0 {
				t.Fatalf("unsafe resume target = %q/%d", turn, sequence)
			}
			if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, j.Turn, failed, nil); !errors.Is(err, chats.ErrStaleContinue) {
				t.Fatalf("unsafe continuation accepted: %v", err)
			}
		})
	}
}

func TestOrdinaryRecoveryDoesNotReplayUnfinishedProviderTool(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	input := agenttest.SubmitTest(t, s, chat.ID, "Check the resource.", "steer")
	s.Model = &agenttest.CapturedPromptModel{Reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
		return agenttest.ResidentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "provider-tool", ToolCallName: "provider_action", ProviderExecuted: true},
			model.StreamPart{Type: model.StreamPartTypeError, Error: errors.New("provider interrupted")},
		), nil
	}}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, input.TurnID)
	if err != nil || current.State != run.StateFailed {
		t.Fatalf("provider break: %v, %v", current, err)
	}
	var saved checkpoint.State
	if err := json.Unmarshal(current.Checkpoint, &saved); err != nil || !saved.RecoveryBlocked {
		t.Fatalf("provider operation was not recorded: %v, %v", saved.RecoveryBlocked, err)
	}
	if turn, _ := agenttest.ContinueTestTarget(t, s, chat); turn != "" {
		t.Fatalf("unfinished provider operation would be replayed: %q", turn)
	}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, input.TurnID, "", nil, nil); !errors.Is(err, chats.ErrStaleRetry) {
		t.Fatalf("unfinished provider operation could be regenerated: %v", err)
	}
}

func TestOrdinaryRecoveryIgnoresToolsFromEarlierTurns(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "Earlier input.", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, j)
	state.History = append(state.History,
		model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ToolCallPart{ToolCallID: "earlier", ToolName: "read", Input: "{}"},
		}},
		model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: "earlier", Output: model.ToolResultOutputContentText{Text: "Earlier result."}},
		}},
	)
	if err := s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}

	input := agenttest.SubmitTest(t, s, chat.ID, "Latest input.", "steer")
	j = agenttest.NextJob(t, s, chat.ID)
	state = agenttest.StartedContinueFixture(t, s, j)
	state.ModelReplayable = new(true)
	agenttest.FinishContinueFixture(t, s, j, state)
	if turn, _ := agenttest.ContinueTestTarget(t, s, chat); turn != "" {
		t.Fatalf("earlier tool blocked regenerating %q", turn)
	}
	if replacement, err := s.Conversations.Regenerate(ctx, "one", chat.ID, input.TurnID, "", nil, nil); err != nil || replacement == input.TurnID {
		t.Fatalf("regenerate without a current tool call = %q, %v", replacement, err)
	}
}

func TestContinueTrackedPlanWithoutNewInput(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	planID := agenttest.SaveTestProposal(t, s, chat.ID, "# Tracked plan")
	if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, planID, nil); err != nil {
		t.Fatal(err)
	}
	first := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, first)
	if err := s.Execution.Finish(ctx, first, state, "stopped", ""); err != nil {
		t.Fatal(err)
	}
	_, resumed, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, planID, "resume")
	if err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err = s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	state.ToolBoundary = new(true)
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, j.Turn); err != nil {
		t.Fatal(err)
	}
	turn, sequence := agenttest.ContinueTestTarget(t, s, chat)
	if turn != resumed || sequence == 0 {
		t.Fatalf("tracked plan continuation = %s/%d, want %s", turn, sequence, resumed)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	if next := agenttest.NextJob(t, s, chat.ID); next.Turn != turn || next.PlanID != planID {
		t.Fatalf("tracked plan started a different turn: %+v", next)
	}
}
