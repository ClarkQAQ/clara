package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/ent/cloud/agentcontext"
	"clara/internal/runtimesettings"
	"clara/pkg/model"
)

type compactionModel struct {
	capturedPromptModel
	limits   runtimesettings.ModelLimits
	generate func(context.Context, model.Call) (*model.Response, error)
}

func (*compactionModel) ModelLimits() (int64, int64, []string)      { return 128000, 4096, nil }
func (m *compactionModel) ImageLimits() runtimesettings.ModelLimits { return m.limits }
func (m *compactionModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	return m.generate(ctx, call)
}

func seedCompactionHistory(t *testing.T, s *Service) string {
	t.Helper()
	chat, err := s.Create(t.Context(), "one", "Context test", false)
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

func TestCloudCompactionOverlapsGeneration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := testService(t)
	id := seedCompactionHistory(t, s)
	m := &compactionModel{}
	if err := m.limits.Apply(map[string]int64{"reserve_tokens": 1000, "background_tokens": 127000, "keep_recent_tokens": 3}); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var summaries atomic.Int32
	m.generate = func(ctx context.Context, call model.Call) (*model.Response, error) {
		if summaries.Add(1) != 1 {
			return nil, errors.New("duplicate summary")
		}
		close(entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
		}
		user := promptLayerText(call, model.MessageRoleUser)
		if !demoSummaryRequest(call) || !strings.Contains(user, "old request") || strings.Contains(user, "recent request") || strings.Contains(user, "pending request") {
			return nil, errors.New("incorrect prefix")
		}
		return demoText("cloud background handoff"), nil
	}
	m.reply = func(ctx context.Context, call model.Call, n int) (model.StreamResponse, error) {
		if n == 1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-entered:
			}
			close(release)
			return residentPartsStream(fixtureToolCall("one", "read", `{"path":"local:///AGENTS.md"}`), model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		}
		user := promptLayerText(call, model.MessageRoleUser)
		if n != 2 || !strings.Contains(user, "cloud background handoff") || !strings.Contains(user, "recent request") || !strings.Contains(user, "pending request") || strings.Contains(user, "old request") {
			return nil, errors.New("foreground lost its suffix or missed the background handoff")
		}
		return residentTextStream("done"), nil
	}
	s.Model = m
	submitTest(t, s, id, "pending request", "steer")
	if err := s.run(ctx, nextJob(t, s, id)); err != nil || summaries.Load() != 1 || len(m.calls) != 2 {
		t.Fatalf("summary=%d steps=%d error=%v", summaries.Load(), len(m.calls), err)
	}
}

func TestCloudRecoversOneFailedRequest(t *testing.T) {
	for _, reason := range []string{"overflow", "length"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			id := seedCompactionHistory(t, s)
			m := &compactionModel{}
			summaries := 0
			m.generate = func(_ context.Context, call model.Call) (*model.Response, error) {
				summaries++
				text := promptLayerText(call, model.MessageRoleUser)
				if !demoSummaryRequest(call) || strings.Contains(text, "pending request") || strings.Contains(promptLayerText(call, model.MessageRoleAssistant), "discard draft") {
					return nil, errors.New("failed attempt or pending input leaked into summary")
				}
				return demoText("recovered handoff"), nil
			}
			m.reply = func(_ context.Context, call model.Call, n int) (model.StreamResponse, error) {
				if n == 1 {
					if reason == "overflow" {
						return nil, &model.ProviderError{ContextTooLargeErr: true}
					}
					return residentPartsStream(
						model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: "discard draft"},
						model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonLength, Usage: model.Usage{OutputTokens: 20}},
					), nil
				}
				text := promptLayerText(call, model.MessageRoleUser)
				if n != 2 || !strings.Contains(text, "recovered handoff") || strings.Count(text, "pending request") != 1 {
					return nil, errors.New("recovery did not preserve the pending input")
				}
				return residentTextStream("final answer"), nil
			}
			s.Model = m
			submitTest(t, s, id, "pending request", "steer")
			if err := s.run(ctx, nextJob(t, s, id)); err != nil || summaries != 1 || len(m.calls) != 2 {
				t.Fatalf("summary=%d attempts=%d error=%v", summaries, len(m.calls), err)
			}
			work, err := workingContext(ctx, s.DB.Client, id)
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
	s := testService(t)
	defer s.closeContextWork()
	id := seedCompactionHistory(t, s)
	m := &compactionModel{}
	if err := m.limits.Apply(map[string]int64{"reserve_tokens": 1000, "background_tokens": 127000, "keep_recent_tokens": 3}); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var summaries atomic.Int32
	m.generate = func(ctx context.Context, _ model.Call) (*model.Response, error) {
		summaries.Add(1)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return demoText("late cloud summary"), nil
		}
	}
	m.reply = func(_ context.Context, call model.Call, n int) (model.StreamResponse, error) {
		if n == 2 {
			user := promptLayerText(call, model.MessageRoleUser)
			if !strings.Contains(user, "late cloud summary") || strings.Contains(user, "old request") || !strings.Contains(user, "first submission") || !strings.Contains(user, "new submission") || !strings.Contains(promptLayerText(call, model.MessageRoleAssistant), "visible answer") {
				return nil, errors.New("lost a late summary or new messages")
			}
		}
		return residentTextStream("visible answer"), nil
	}
	s.Model = m
	submitTest(t, s, id, "first submission", "steer")
	if err := s.run(ctx, nextJob(t, s, id)); err != nil {
		t.Fatal(err)
	}
	before, err := workingContext(ctx, s.DB.Client, id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	entry := s.summaries[id]
	s.mu.Unlock()
	if entry == nil {
		t.Fatal("no summary worker after foreground completion")
	}
	done := entry.work.Done()
	close(release)
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-done:
	}
	if shutdown {
		s.closeContextWork()
	} else {
		s.contextWorkers.Wait()
	}
	after, err := workingContext(ctx, s.DB.Client, id)
	if err != nil || !strings.Contains(string(after.PromptWindow), "late cloud summary") || before.Version != after.Version || string(before.History) != string(after.History) {
		t.Fatalf("missing checkpoint or foreground revision changed: summaries=%d err=%v", summaries.Load(), err)
	}
	if shutdown {
		return
	}
	submitTest(t, s, id, "new submission", "steer")
	if err := s.run(ctx, nextJob(t, s, id)); err != nil || len(m.calls) != 2 || summaries.Load() != 1 {
		t.Fatalf("summary=%d steps=%d err=%v", summaries.Load(), len(m.calls), err)
	}
}
