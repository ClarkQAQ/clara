package compaction_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/ent/cloud/agentcontext"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/pkg/model"
)

func seedCompactionHistory(t *testing.T, s *agent.Service) string {
	t.Helper()
	chat, err := s.Conversations.Create(t.Context(), "one", "Context test", false)
	if err != nil {
		t.Fatal(err)
	}
	history, err := json.Marshal([]model.Message{
		model.NewUserMessage("old request"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "old result"}}},
		model.NewUserMessage("recent request"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "ok"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(chat.ID)).SetHistory(history).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	return chat.ID
}

type promptedCompactionModel struct{ agenttest.CompactionModel }

func (*promptedCompactionModel) ModelPrompts() (string, string) {
	return "background-all", "background-agent"
}

func TestCloudCompactionOverlapsGeneration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := agenttest.New(t)
	id := seedCompactionHistory(t, s)
	m := &promptedCompactionModel{}
	if err := m.Limits.Apply(map[string]int64{"reserve_tokens": 1000, "background_tokens": 127000, "keep_recent_tokens": 3}); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var summaries atomic.Int32
	m.Summarize = func(ctx context.Context, call model.Call) (*model.Response, error) {
		if summaries.Add(1) != 1 {
			return nil, errors.New("duplicate summary")
		}
		close(entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
		}
		policy := agenttest.PromptLayerText(call, model.MessageRoleDeveloper)
		if !strings.HasPrefix(policy, "background-all") || strings.Contains(policy, "background-agent") {
			return nil, errors.New("wrong model prompt in background summary")
		}
		user := agenttest.PromptLayerText(call, model.MessageRoleUser)
		if !demo.DemoSummaryRequest(call) || !strings.Contains(user, "old request") || strings.Contains(user, "recent request") || strings.Contains(user, "pending request") {
			return nil, errors.New("incorrect prefix")
		}
		return demo.DemoText("cloud background handoff"), nil
	}
	m.Reply = func(ctx context.Context, call model.Call, n int) (model.StreamResponse, error) {
		policy := agenttest.PromptLayerText(call, model.MessageRoleDeveloper)
		if strings.Count(policy, "background-all") != 1 || strings.Count(policy, "background-agent") != 1 {
			return nil, errors.New("foreground model prompts changed around compaction")
		}
		if n == 1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-entered:
			}
			close(release)
			return agenttest.ResidentPartsStream(agenttest.FixtureToolCall("one", "read", `{"path":"local:///AGENTS.md"}`), model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		}
		user := agenttest.PromptLayerText(call, model.MessageRoleUser)
		if n != 2 || !strings.Contains(user, "cloud background handoff") || !strings.Contains(user, "recent request") || !strings.Contains(user, "pending request") || strings.Contains(user, "old request") {
			return nil, errors.New("foreground lost its suffix or missed the background handoff")
		}
		return agenttest.ResidentTextStream("done"), nil
	}
	s.Model = m
	agenttest.SubmitTest(t, s, id, "pending request", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, id)); err != nil || summaries.Load() != 1 || len(m.Calls) != 2 {
		t.Fatalf("summary=%d steps=%d error=%v", summaries.Load(), len(m.Calls), err)
	}
}

func TestCloudRecoversOneFailedRequest(t *testing.T) {
	for _, reason := range []string{"overflow", "length"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			id := seedCompactionHistory(t, s)
			m := &agenttest.CompactionModel{}
			summaries := 0
			m.Summarize = func(_ context.Context, call model.Call) (*model.Response, error) {
				summaries++
				text := agenttest.PromptLayerText(call, model.MessageRoleUser)
				if !demo.DemoSummaryRequest(call) || strings.Contains(text, "pending request") || strings.Contains(agenttest.PromptLayerText(call, model.MessageRoleAssistant), "discard draft") {
					return nil, errors.New("failed attempt or pending input leaked into summary")
				}
				return demo.DemoText("recovered handoff"), nil
			}
			m.Reply = func(_ context.Context, call model.Call, n int) (model.StreamResponse, error) {
				if n == 1 {
					if reason == "overflow" {
						return nil, &model.ProviderError{ContextTooLargeErr: true}
					}
					return agenttest.ResidentPartsStream(
						model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: "discard draft"},
						model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonLength, Usage: model.Usage{OutputTokens: 20}},
					), nil
				}
				text := agenttest.PromptLayerText(call, model.MessageRoleUser)
				if n != 2 || !strings.Contains(text, "recovered handoff") || strings.Count(text, "pending request") != 1 {
					return nil, errors.New("recovery did not preserve the pending input")
				}
				return agenttest.ResidentTextStream("final answer"), nil
			}
			s.Model = m
			agenttest.SubmitTest(t, s, id, "pending request", "steer")
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, id)); err != nil || summaries != 1 || len(m.Calls) != 2 {
				t.Fatalf("summary=%d attempts=%d error=%v", summaries, len(m.Calls), err)
			}
			work, err := chatlog.WorkingContext(ctx, s.DB.Client, id)
			if err != nil || strings.Contains(string(work.History), "discard draft") || !strings.Contains(string(work.History), "final answer") {
				t.Fatal("bad final checkpoint", err)
			}
		})
	}
}

func TestCloudBackgroundSummaryAfterReply(t *testing.T) {
	t.Run("next turn", func(t *testing.T) { testCloudLateSummary(t, false) })
	t.Run("shutdown", func(t *testing.T) { testCloudLateSummary(t, true) })
}

func testCloudLateSummary(t *testing.T, shutdown bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := agenttest.New(t)
	defer s.Context.CloseContextWork()
	id := seedCompactionHistory(t, s)
	m := &agenttest.CompactionModel{}
	if err := m.Limits.Apply(map[string]int64{"reserve_tokens": 1000, "background_tokens": 127000, "keep_recent_tokens": 3}); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var summaries atomic.Int32
	m.Summarize = func(ctx context.Context, _ model.Call) (*model.Response, error) {
		summaries.Add(1)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return demo.DemoText("late cloud summary"), nil
		}
	}
	m.Reply = func(_ context.Context, call model.Call, n int) (model.StreamResponse, error) {
		if n == 2 {
			user := agenttest.PromptLayerText(call, model.MessageRoleUser)
			if !strings.Contains(user, "late cloud summary") || strings.Contains(user, "old request") || !strings.Contains(user, "first submission") || !strings.Contains(user, "new submission") || !strings.Contains(agenttest.PromptLayerText(call, model.MessageRoleAssistant), "visible answer") {
				return nil, errors.New("lost a late summary or new messages")
			}
		}
		return agenttest.ResidentTextStream("visible answer"), nil
	}
	s.Model = m
	agenttest.SubmitTest(t, s, id, "first submission", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, id)); err != nil {
		t.Fatal(err)
	}
	before, err := chatlog.WorkingContext(ctx, s.DB.Client, id)
	if err != nil {
		t.Fatal(err)
	}
	entry := s.Context.ActiveSummary(id)
	if entry == nil {
		t.Fatal("no summary worker after foreground completion")
	}
	done := entry.Work.Done()
	close(release)
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-done:
	}
	if shutdown {
		s.Context.CloseContextWork()
	} else {
		s.Context.Wait()
	}
	after, err := chatlog.WorkingContext(ctx, s.DB.Client, id)
	if err != nil || !strings.Contains(string(after.PromptWindow), "late cloud summary") || before.Version != after.Version || string(before.History) != string(after.History) {
		t.Fatalf("missing checkpoint or foreground revision changed: summaries=%d err=%v", summaries.Load(), err)
	}
	if shutdown {
		return
	}
	agenttest.SubmitTest(t, s, id, "new submission", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, id)); err != nil || len(m.Calls) != 2 || summaries.Load() != 1 {
		t.Fatalf("summary=%d steps=%d err=%v", summaries.Load(), len(m.Calls), err)
	}
}
