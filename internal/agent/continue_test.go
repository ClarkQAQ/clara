package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/turninput"
	"clara/internal/relay"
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
		if err := json.Unmarshal([]byte(rows[i].Callback), &callback); err != nil || callback.Status != expected ||
			callback.DispatchID != dispatch || callback.TurnID != turn || !callback.Read {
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
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "write-once", ToolCallName: "exec_command",
				ToolCallInput: `{"cmd":"printf once >> continue.txt","workdir":"local:///mnt/space"}`},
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
	finishContinueFixture(t, s, j, state)
	submitTest(t, s, chat.ID, "Keep this queued", "queue")
	turn, sequence := continueTestTarget(t, s, chat)
	if turn != input.TurnID || sequence <= 0 {
		t.Fatalf("resume target = %q/%d", turn, sequence)
	}
	if _, err := s.Regenerate(ctx, "one", chat.ID, turn, "", nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("legacy client could regenerate a resumable turn: %v", err)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence+1, nil); !errors.Is(err, ErrStaleContinue) {
		t.Fatalf("wrong failure sequence accepted: %v", err)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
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
	q := queueTest(t, s, chat.ID)
	if !q.Paused || len(q.Messages) != 1 || q.Messages[0].Text != "Keep this queued" {
		t.Fatalf("queue changed during continuation: %+v", q)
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
		var err error
		turn, sequence, err = ContinueTarget(t.Context(), tx, chat)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return turn, sequence
}
