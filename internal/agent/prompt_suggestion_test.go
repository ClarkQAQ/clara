package agent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/logging"
	"clara/pkg/model"
)

func TestPromptSuggestionDispatch(t *testing.T) {
	forEachBranchDatabase(t, checkPromptSuggestionDispatch)
}

func checkPromptSuggestionDispatch(t *testing.T, s *Service) {
	ctx := t.Context()
	ordinary := ordinaryTest(t, s)
	temporary, err := s.CreateTemporaryConversation(ctx, "one", "", "")
	if err != nil {
		t.Fatal(err)
	}
	m := &promptSuggestionModel{}
	s.Model = m
	for _, chat := range []*ent.Conversation{ordinary, temporary} {
		turn := submitTest(t, s, chat.ID, "hello", "steer").TurnID
		if err := s.dispatch(ctx); err != nil {
			t.Fatal(err)
		}
		s.workers.Wait()
		got := s.DB.Conversation.GetX(ctx, chat.ID)
		if got.SuggestionTurnID != turn || got.PromptSuggestion != "补上回归测试" {
			t.Fatalf("%s suggestion = %q, turn = %q, want %q", chat.Kind, got.PromptSuggestion, got.SuggestionTurnID, turn)
		}
		change := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(PromptSuggestionEvent)).OnlyX(ctx)
		if change.Body != "" || change.TurnID != "" || len(transcript(t, s, chat.ID)) != 2 {
			t.Fatal("suggestion leaked into timeline content")
		}
	}
	if m.sources.Load() != 2 || m.calls.Load() != 2 {
		t.Fatalf("source captures = %d, predictions = %d", m.sources.Load(), m.calls.Load())
	}
	branch, err := s.Branch(ctx, "one", ordinary.ID, "", "")
	if err != nil || branch.PromptSuggestion != "" || branch.SuggestionTurnID != "" {
		t.Fatalf("branch inherited suggestion: %v", err)
	}
	submitTest(t, s, ordinary.ID, "NO_SUGGESTION", "steer")
	if got := s.DB.Conversation.GetX(ctx, ordinary.ID); got.PromptSuggestion != "" || got.SuggestionTurnID != "" {
		t.Fatal("new run inherited a suggestion")
	}
	if err := s.dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	if chat := s.DB.Conversation.GetX(ctx, ordinary.ID); chat.PromptSuggestion != "" || chat.SuggestionTurnID != "" {
		t.Fatal("unexpected suggestion for empty response")
	}
	countTest(t, 2, s.DB.Event.Query().Where(event.ConversationIDEQ(ordinary.ID), event.KindEQ(PromptSuggestionEvent)))
}

func TestPromptSuggestionSkipsPersonalAgent(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).SetComposer([]byte(`{"promptSuggestions":true}`)).ExecX(ctx)
	m := &promptSuggestionModel{}
	s.Model = m
	chat, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	check := func(turn, channel string) {
		t.Helper()
		if err := s.Clara.dispatch(ctx); err != nil {
			t.Fatal(err)
		}
		s.Clara.workers.Wait()
		if r := s.DB.Run.GetX(ctx, turn); r.State != run.StateCompleted {
			t.Fatalf("personal run state = %s (%s)", r.State, r.Error)
		}
		if channel != "" {
			countTest(t, 1, s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant"), message.ChannelIDEQ(channel)))
		}
		got := s.DB.Conversation.GetX(ctx, chat.ID)
		if m.sources.Load() != 0 || m.calls.Load() != 0 || got.SuggestionTurnID != "" || got.PromptSuggestion != "" {
			t.Fatalf("personal agent captured %d sources, made %d predictions, saved %q", m.sources.Load(), m.calls.Load(), got.PromptSuggestion)
		}
		countTest(t, 0, s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(PromptSuggestionEvent)))
	}
	check(submitTest(t, s, chat.ID, "hello", "steer").TurnID, "web")
	const binding = "suggestion-channel"
	credential := []byte("fixture")
	s.DB.ChannelBinding.Create().SetID(binding).SetAccountID("one").SetPlatform("telegram").SetPeer("123").
		SetCredential(credential).SetCredentialHash(binding).SetEnabled(true).ExecX(ctx)
	turn, err := s.Clara.SendChannel(ctx, "one", chat.ID, "hello", "from-channel", binding, "reply", credential, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(turn, binding)
	countTest(t, 1, s.DB.ChannelDelivery.Query())
	turn, err = s.Clara.Enqueue(ctx, "one", chat.ID, "automation", "check", "auto-test")
	if err != nil {
		t.Fatal(err)
	}
	check(turn, "")
}

type promptSuggestionModel struct {
	Demo
	sources atomic.Int32
	calls   atomic.Int32
	predict func(context.Context) (*model.Response, error)
}

func (m *promptSuggestionModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	if model.SuggestionRequestFrom(ctx) != nil {
		m.sources.Add(1)
	}
	return m.Demo.Stream(ctx, call)
}

func (m *promptSuggestionModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if !model.IsSuggestion(ctx) {
		return m.Demo.Generate(ctx, call)
	}
	m.calls.Add(1)
	if m.predict == nil {
		return m.Demo.Generate(ctx, call)
	}
	return m.predict(ctx)
}

func TestPromptSuggestionSupersededOnAnotherWorker(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	started, release := make(chan struct{}), make(chan struct{})
	first := submitTest(t, s, chat.ID, "first", "steer")
	s.Model = &promptSuggestionModel{predict: func(ctx context.Context) (*model.Response, error) {
		if logging.RunID(ctx) != first.TurnID {
			t.Error("prediction lost the main run ID")
		}
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return demoText("stale suggestion"), nil
		}
	}}
	if err := s.dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first prediction did not start")
	}
	other := New(s.DB, s.Blobs, nil, Demo{}, 1, s.Log)
	second := submitTest(t, other, chat.ID, "second", "steer")
	if err := other.dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	other.workers.Wait()
	close(release)
	s.workers.Wait()
	got := s.DB.Conversation.GetX(ctx, chat.ID)
	if got.SuggestionTurnID != second.TurnID || got.PromptSuggestion != "补上回归测试" {
		t.Fatalf("late prediction overwrote the newest result: %q", got.PromptSuggestion)
	}
	countTest(t, 1, s.DB.Event.Query().Where(event.KindEQ(PromptSuggestionEvent)))
}

func TestPromptSuggestionCancellation(t *testing.T) {
	for _, action := range []string{"next turn", "disable", "regenerate", "discard temporary", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			chat := ordinaryTest(t, s)
			if action == "discard temporary" {
				var err error
				chat, err = s.CreateTemporaryConversation(ctx, "one", "", "")
				if err != nil {
					t.Fatal(err)
				}
			}
			started := make(chan struct{})
			canceled := make(chan struct{})
			m := &promptSuggestionModel{predict: func(ctx context.Context) (*model.Response, error) {
				close(started)
				<-ctx.Done()
				close(canceled)
				reply := demoText("obsolete")
				reply.Usage = model.Usage{TotalTokens: 31}
				return reply, nil
			}}
			s.Model = m
			input := submitTest(t, s, chat.ID, "hello", "steer")
			worker, cancel := context.WithCancel(ctx)
			defer cancel()
			if err := s.dispatch(worker); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("prediction did not start")
			}
			if r := s.DB.Run.GetX(ctx, input.TurnID); r.State != run.StateCompleted {
				t.Fatal("prediction blocked the main turn")
			}
			if !s.PromptSuggestionPending(input.TurnID) {
				t.Fatal("active prediction missing from pending state")
			}
			usage, err := monthUsage(ctx, s.DB.Client, "one")
			if err != nil {
				t.Fatal(err)
			}
			switch action {
			case "next turn":
				submitTest(t, s, chat.ID, "new input", "steer")
			case "regenerate":
				_, err = s.Regenerate(ctx, "one", chat.ID, input.TurnID, "", nil, nil)
			case "disable":
				err = s.DB.Write(ctx, func(tx *ent.Tx) error {
					if _, err := s.DB.LockAccount(ctx, tx, "one"); err != nil {
						return err
					}
					if err := tx.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).
						SetComposer([]byte(`{"promptSuggestions":false}`)).Exec(ctx); err != nil {
						return err
					}
					return s.ClearPromptSuggestions(ctx, tx, "one")
				})
			case "discard temporary":
				err = s.DiscardTemporaryConversation(ctx, "one", chat.ID)
			case "shutdown":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-canceled:
			case <-time.After(5 * time.Second):
				t.Fatal("prediction did not stop")
			}
			s.workers.Wait()
			total, err := monthUsage(ctx, s.DB.Client, "one")
			if err != nil || total-usage != 31 {
				t.Fatalf("late usage = %d, err = %v", total-usage, err)
			}
			if action != "discard temporary" {
				if got := s.DB.Conversation.GetX(ctx, chat.ID); got.PromptSuggestion != "" || got.SuggestionTurnID != "" {
					t.Fatal("late suggestion was saved")
				}
			}
			if s.PromptSuggestionPending(input.TurnID) {
				t.Fatal("canceled prediction remained pending")
			}
			want := 0
			if action == "disable" || action == "shutdown" {
				want = 1
			}
			countTest(t, want, s.DB.Event.Query().Where(event.KindEQ(PromptSuggestionEvent)))
		})
	}
}

func TestPromptSuggestionEligibility(t *testing.T) {
	for _, reason := range []string{"disabled", "queued", "pending plan", "pending question", "model error"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			chat := ordinaryTest(t, s)
			m := &promptSuggestionModel{predict: func(context.Context) (*model.Response, error) {
				return nil, errors.New("prediction failed")
			}}
			s.Model = m
			var err error
			var turn string
			switch reason {
			case "pending plan":
				if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
					t.Fatal(err)
				}
				turn = submitTest(t, s, chat.ID, "PLAN_TEST", "steer").TurnID
			case "pending question":
				turn = submitTest(t, s, chat.ID, "QUESTION_UI_TEST ASYNC", "steer").TurnID
			default:
				turn = submitTest(t, s, chat.ID, "hello", "steer").TurnID
				if reason == "disabled" {
					err = s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).
						SetComposer([]byte(`{"promptSuggestions":false}`)).Exec(ctx)
				} else if reason == "queued" {
					submitTest(t, s, chat.ID, "another", "queue")
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := s.dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			s.workers.Wait()
			if r := s.DB.Run.GetX(ctx, turn); r.State != run.StateCompleted {
				t.Fatalf("run state = %s (%s)", r.State, r.Error)
			}
			want := int32(0)
			if reason == "model error" {
				want = 1
			}
			got := s.DB.Conversation.GetX(ctx, chat.ID)
			if m.calls.Load() != want || got.PromptSuggestion != "" || got.SuggestionTurnID != "" {
				t.Fatalf("unexpected prediction, calls = %d", m.calls.Load())
			}
			countTest(t, int(want), s.DB.Event.Query().Where(event.KindEQ(PromptSuggestionEvent)))
		})
	}
}
