package suggestions_test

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
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/chat/cloud/suggestions"
	accounting "clara/internal/selected/chat/cloud/usage"
	"clara/pkg/model"
)

func TestPromptSuggestionDispatch(t *testing.T) {
	agenttest.ForEachBranchDatabase(t, checkPromptSuggestionDispatch)
}

func checkPromptSuggestionDispatch(t *testing.T, s *agent.Service) {
	ctx := t.Context()
	ordinary := agenttest.OrdinaryTest(t, s)
	temporary, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "", "")
	if err != nil {
		t.Fatal(err)
	}
	m := &promptSuggestionModel{}
	s.Model = m
	for _, chat := range []*ent.Conversation{ordinary, temporary} {
		turn := agenttest.SubmitTest(t, s, chat.ID, "hello", "steer").TurnID
		if err := s.Workers.Dispatch(ctx); err != nil {
			t.Fatal(err)
		}
		s.Background.Wait()
		got := s.DB.Conversation.GetX(ctx, chat.ID)
		if got.SuggestionTurnID != turn || got.PromptSuggestion != "补上回归测试" {
			t.Fatalf("%s suggestion = %q, turn = %q, want %q", chat.Kind, got.PromptSuggestion, got.SuggestionTurnID, turn)
		}
		change := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(suggestions.PromptSuggestionEvent)).OnlyX(ctx)
		if change.Body != "" || change.TurnID != "" || len(agenttest.Transcript(t, s, chat.ID)) != 2 {
			t.Fatal("suggestion leaked into timeline content")
		}
	}
	if m.sources.Load() != 2 || m.calls.Load() != 2 {
		t.Fatalf("source captures = %d, predictions = %d", m.sources.Load(), m.calls.Load())
	}
	branch, err := s.Conversations.Branch(ctx, "one", ordinary.ID, "", "")
	if err != nil || branch.PromptSuggestion != "" || branch.SuggestionTurnID != "" {
		t.Fatalf("branch inherited suggestion: %v", err)
	}
	agenttest.SubmitTest(t, s, ordinary.ID, "NO_SUGGESTION", "steer")
	if got := s.DB.Conversation.GetX(ctx, ordinary.ID); got.PromptSuggestion != "" || got.SuggestionTurnID != "" {
		t.Fatal("new run inherited a suggestion")
	}
	if err := s.Workers.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	s.Background.Wait()
	if chat := s.DB.Conversation.GetX(ctx, ordinary.ID); chat.PromptSuggestion != "" || chat.SuggestionTurnID != "" {
		t.Fatal("unexpected suggestion for empty response")
	}
	agenttest.CountTest(t, 2, s.DB.Event.Query().Where(event.ConversationIDEQ(ordinary.ID), event.KindEQ(suggestions.PromptSuggestionEvent)))
}

func TestPromptSuggestionSkipsPersonalAgent(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).SetComposer([]byte(`{"promptSuggestions":true}`)).ExecX(ctx)
	m := &promptSuggestionModel{}
	s.Model = m
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	check := func(turn, channel string) {
		t.Helper()
		if err := s.Workers.DispatchResident(ctx); err != nil {
			t.Fatal(err)
		}
		s.Workers.WaitResident()
		if r := s.DB.Run.GetX(ctx, turn); r.State != run.StateCompleted {
			t.Fatalf("personal run state = %s (%s)", r.State, r.Error)
		}
		if channel != "" {
			agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant"), message.ChannelIDEQ(channel)))
		}
		got := s.DB.Conversation.GetX(ctx, chat.ID)
		if m.sources.Load() != 0 || m.calls.Load() != 0 || got.SuggestionTurnID != "" || got.PromptSuggestion != "" {
			t.Fatalf("personal agent captured %d sources, made %d predictions, saved %q", m.sources.Load(), m.calls.Load(), got.PromptSuggestion)
		}
		agenttest.CountTest(t, 0, s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(suggestions.PromptSuggestionEvent)))
	}
	check(agenttest.SubmitTest(t, s, chat.ID, "hello", "steer").TurnID, "web")
	const binding = "suggestion-channel"
	credential := []byte("fixture")
	s.DB.ChannelBinding.Create().SetID(binding).SetAccountID("one").SetPlatform("telegram").SetPeer("123").
		SetCredential(credential).SetCredentialHash(binding).SetEnabled(true).ExecX(ctx)
	turn, err := s.Conversations.SendChannel(ctx, "one", chat.ID, "hello", "from-channel", binding, "reply", credential, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(turn, binding)
	agenttest.CountTest(t, 1, s.DB.ChannelDelivery.Query())
	turn, err = s.Conversations.Enqueue(ctx, "one", chat.ID, "automation", "check", "auto-test")
	if err != nil {
		t.Fatal(err)
	}
	check(turn, "")
}

type promptSuggestionModel struct {
	demo.Fixture
	sources atomic.Int32
	calls   atomic.Int32
	predict func(context.Context) (*model.Response, error)
}

func (m *promptSuggestionModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	if model.SuggestionRequestFrom(ctx) != nil {
		m.sources.Add(1)
	}
	return m.Fixture.Stream(ctx, call)
}

func (m *promptSuggestionModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if !model.IsSuggestion(ctx) {
		return m.Fixture.Generate(ctx, call)
	}
	m.calls.Add(1)
	if m.predict == nil {
		return m.Fixture.Generate(ctx, call)
	}
	return m.predict(ctx)
}

func TestPromptSuggestionSupersededOnAnotherWorker(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	started, release := make(chan struct{}), make(chan struct{})
	first := agenttest.SubmitTest(t, s, chat.ID, "first", "steer")
	s.Model = &promptSuggestionModel{predict: func(ctx context.Context) (*model.Response, error) {
		if logging.RunID(ctx) != first.TurnID {
			t.Error("prediction lost the main run ID")
		}
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return demo.DemoText("stale suggestion"), nil
		}
	}}
	if err := s.Workers.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first prediction did not start")
	}
	other := agent.New(s.DB, s.Blobs, nil, demo.Fixture{}, 1, s.Log)
	second := agenttest.SubmitTest(t, other, chat.ID, "second", "steer")
	if err := other.Workers.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	other.Background.Wait()
	close(release)
	s.Background.Wait()
	got := s.DB.Conversation.GetX(ctx, chat.ID)
	if got.SuggestionTurnID != second.TurnID || got.PromptSuggestion != "补上回归测试" {
		t.Fatalf("late prediction overwrote the newest result: %q", got.PromptSuggestion)
	}
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.KindEQ(suggestions.PromptSuggestionEvent)))
}

func TestPromptSuggestionCancellation(t *testing.T) {
	for _, action := range []string{"next turn", "disable", "regenerate", "discard temporary", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			chat := agenttest.OrdinaryTest(t, s)
			if action == "discard temporary" {
				var err error
				chat, err = s.Conversations.CreateTemporaryConversation(ctx, "one", "", "")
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
				reply := demo.DemoText("obsolete")
				reply.Usage = model.Usage{TotalTokens: 31}
				return reply, nil
			}}
			s.Model = m
			input := agenttest.SubmitTest(t, s, chat.ID, "hello", "steer")
			worker, cancel := context.WithCancel(ctx)
			defer cancel()
			if err := s.Workers.Dispatch(worker); err != nil {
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
			if !s.Suggestions.Pending(input.TurnID) {
				t.Fatal("active prediction missing from pending state")
			}
			usage, err := accounting.MonthUsage(ctx, s.DB.Client, "one")
			if err != nil {
				t.Fatal(err)
			}
			switch action {
			case "next turn":
				agenttest.SubmitTest(t, s, chat.ID, "new input", "steer")
			case "regenerate":
				_, err = s.Conversations.Regenerate(ctx, "one", chat.ID, input.TurnID, "", nil, nil)
			case "disable":
				err = s.DB.Write(ctx, func(tx *ent.Tx) error {
					if _, err := s.DB.LockAccount(ctx, tx, "one"); err != nil {
						return err
					}
					if err := tx.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).
						SetComposer([]byte(`{"promptSuggestions":false}`)).Exec(ctx); err != nil {
						return err
					}
					return s.Suggestions.Clear(ctx, tx, "one")
				})
			case "discard temporary":
				err = s.Conversations.DiscardTemporaryConversation(ctx, "one", chat.ID)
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
			s.Background.Wait()
			total, err := accounting.MonthUsage(ctx, s.DB.Client, "one")
			if err != nil || total-usage != 31 {
				t.Fatalf("late usage = %d, err = %v", total-usage, err)
			}
			if action != "discard temporary" {
				if got := s.DB.Conversation.GetX(ctx, chat.ID); got.PromptSuggestion != "" || got.SuggestionTurnID != "" {
					t.Fatal("late suggestion was saved")
				}
			}
			if s.Suggestions.Pending(input.TurnID) {
				t.Fatal("canceled prediction remained pending")
			}
			want := 0
			if action == "disable" || action == "shutdown" {
				want = 1
			}
			agenttest.CountTest(t, want, s.DB.Event.Query().Where(event.KindEQ(suggestions.PromptSuggestionEvent)))
		})
	}
}

func TestPromptSuggestionEligibility(t *testing.T) {
	for _, reason := range []string{"disabled", "queued", "pending plan", "pending question", "model error"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			chat := agenttest.OrdinaryTest(t, s)
			m := &promptSuggestionModel{predict: func(context.Context) (*model.Response, error) {
				return nil, errors.New("prediction failed")
			}}
			s.Model = m
			var err error
			var turn string
			switch reason {
			case "pending plan":
				if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
					t.Fatal(err)
				}
				turn = agenttest.SubmitTest(t, s, chat.ID, "PLAN_TEST", "steer").TurnID
			case "pending question":
				turn = agenttest.SubmitTest(t, s, chat.ID, "QUESTION_UI_TEST ASYNC", "steer").TurnID
			default:
				turn = agenttest.SubmitTest(t, s, chat.ID, "hello", "steer").TurnID
				switch reason {
				case "disabled":
					err = s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).
						SetComposer([]byte(`{"promptSuggestions":false}`)).Exec(ctx)
				case "queued":
					agenttest.SubmitTest(t, s, chat.ID, "another", "queue")
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Workers.Dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			s.Background.Wait()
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
			agenttest.CountTest(t, int(want), s.DB.Event.Query().Where(event.KindEQ(suggestions.PromptSuggestionEvent)))
		})
	}
}
