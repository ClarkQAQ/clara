package prompt_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

type trialModel struct {
	model.LanguageModel
	name  string
	first func(context.Context, model.Call) (*model.Response, error)
	calls atomic.Int32
}

func (m *trialModel) Provider() string { return "offline" }
func (m *trialModel) Model() string    { return m.name }
func (m *trialModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if m.calls.Add(1) == 1 && m.first != nil {
		return m.first(ctx, call)
	}
	return trialSummary("keep the original directory"), nil
}

func trialSummary(body string) *model.Response {
	return &model.Response{FinishReason: model.FinishReasonStop, Content: model.ResponseContent{model.TextContent{Text: body}}, Usage: model.Usage{InputTokens: 150, OutputTokens: 5, TotalTokens: 155}}
}

func summaryTrial() prompt.Compactor {
	return prompt.Compactor{Force: true, Scope: prompt.SummaryScope{Conversation: "one", Branch: "main-1", Source: "workspace-1"}}
}

func TestSummaryCandidatePreservesAppendedMessagesAndWindow(t *testing.T) {
	ctx := t.Context()
	m := &trialModel{name: "small"}
	session, err := core.NewSession(ctx, core.NewAgent(m), nil)
	if err != nil {
		t.Fatal(err)
	}
	history := []model.Message{submission("keep the original directory"), {Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "acknowledged"}}}}
	_, window, err := (prompt.Window{}).Prepare(history, nil)
	if err != nil {
		t.Fatal(err)
	}
	compactor := summaryTrial()
	compactor.Scope.Conversation = session.ID()
	compactor.Transcript = window.Prefix
	p, err := compactor.StartSummary(ctx, m, "base", history)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Cancel()
	added := []model.Message{
		submission("sent after snapshot"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "one", ToolName: "list", Input: "{}"}}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "one", Output: model.ToolResultOutputContentText{Text: "folder"}}}},
		model.NewUserMessage("unsent", model.FilePart{Filename: "source.png", MediaType: "image/png", Data: []byte("data")}),
	}
	history = append(history, added...)
	_, window, err = window.Prepare(history, nil)
	if err != nil {
		t.Fatal(err)
	}
	compactor.Transcript = window.Prefix
	compactor.PendingFrom = new(len(history) - 1)
	compactor.Candidate = p
	var mapped prompt.Window
	compactor.AssembleCompacted = func(candidate []model.Message, anchors []int) ([]model.Message, error) {
		mapped, err = window.Remap(candidate, anchors)
		return candidate, err
	}
	usage, err := p.Result()
	if err != nil || usage.TotalTokens != 155 || usage.CacheReadReported {
		t.Fatalf("background usage %+v %v", usage, err)
	}
	out, err := compactor.Fit(ctx, m, "base", history, nil)
	if err != nil || !p.Applied() || m.calls.Load() != 1 {
		t.Fatalf("candidate applied %v calls %d err %v", p.Applied(), m.calls.Load(), err)
	}
	if len(out) < len(added)+1 || !reflect.DeepEqual(out[len(out)-len(added):], added) || !mapped.Matches(out) {
		t.Fatalf("changed suffix or anchors %+v", out)
	}
	if err := session.RewritePrompt(ctx, func([]model.Message, json.RawMessage, []core.InputSnapshot) ([]model.Message, json.RawMessage, error) {
		raw, err := mapped.Marshal()
		return out, raw, err
	}); err != nil {
		t.Fatal(err)
	}
	saved, raw := session.PromptSnapshot()
	restored, err := prompt.LoadWindow(raw)
	if err != nil || !restored.Matches(saved) {
		t.Fatalf("window and history diverged %v", err)
	}
}

func TestSummaryCandidateFallsBack(t *testing.T) {
	for _, reason := range []string{"conversation", "branch", "source", "model", "base", "summary_system", "instructions", "rewrite", "rollback", "projection", "cancel", "incomplete", "overflow", "budget", "already_used"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			m := &trialModel{name: "trial"}
			m.first = func(_ context.Context, _ model.Call) (*model.Response, error) {
				switch reason {
				case "incomplete":
					return &model.Response{FinishReason: model.FinishReasonLength}, nil
				case "overflow":
					return nil, &model.ProviderError{StatusCode: 400, ContextTooLargeErr: true}
				case "budget":
					return trialSummary(strings.Repeat("too large", 2000)), nil
				default:
					return trialSummary("stale"), nil
				}
			}
			c := summaryTrial()
			history := []model.Message{submission("first"), submission("second")}
			system := "original"
			p, err := c.StartSummary(ctx, m, system, history)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Cancel()
			<-p.Done()
			c.Candidate = p
			switch reason {
			case "conversation":
				c.Scope.Conversation = "other"
			case "branch":
				c.Scope.Branch = "new-branch"
			case "source":
				c.Scope.Source = "replacement"
			case "model":
				m.name = "other"
			case "base":
				system = "changed"
			case "summary_system":
				c.SummarySystem = new("changed")
			case "instructions":
				c.Instructions = "changed"
			case "rewrite":
				history[0] = submission("edit")
			case "rollback":
				history = history[:1]
			case "projection":
				c.Project = func(messages []model.Message) []model.Message {
					return append([]model.Message{model.NewDeveloperMessage("new source")}, messages...)
				}
			case "cancel":
				p.Cancel()
			case "budget":
				c.BudgetBytes = 1000
			case "already_used":
				if _, err := c.Fit(ctx, m, system, history, nil); err != nil || !p.Applied() {
					t.Fatal(err)
				}
			}
			out, err := c.Fit(ctx, m, system, history, nil)
			if err != nil || m.calls.Load() != 2 || !strings.Contains(windowText(out), "keep the original directory") || strings.Contains(windowText(out), "stale") {
				t.Fatalf("fallback failed %d %+v %v", m.calls.Load(), out, err)
			}
		})
	}
}

func TestSummaryCandidateNeverWaitsForBackground(t *testing.T) {
	entered := make(chan struct{})
	m := &trialModel{name: "slow", first: func(ctx context.Context, call model.Call) (*model.Response, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	history := []model.Message{submission("candidate")}
	c := summaryTrial()
	p, err := c.StartSummary(t.Context(), m, "", history)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Cancel()
	<-entered
	c.Candidate = p
	if _, err := c.Fit(t.Context(), m, "", history, nil); err != nil || p.Applied() {
		t.Fatalf("synchronous fallback %v", err)
	}
	if _, err := p.Result(); !errors.Is(err, context.Canceled) {
		t.Fatalf("still running %v", err)
	}
	unmatched := []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "unmatched"}}}}
	if _, err := c.StartSummary(t.Context(), m, "", unmatched); err == nil {
		t.Fatal("accepted an incomplete tool exchange")
	}
}

// Compare foreground preparation cost separately from speculative work. The
// fixture has no network latency or real provider charges.
func BenchmarkSummaryCandidate(b *testing.B) {
	for _, mode := range []string{"synchronous", "reused", "invalidated"} {
		b.Run(mode, func(b *testing.B) {
			history := []model.Message{submission("keep the original directory"), {Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: strings.Repeat("background ", 1024)}}}}
			var background, discarded, foreground, wrong int
			for b.Loop() {
				b.StopTimer()
				c := summaryTrial()
				m := &trialModel{name: "offline"}
				if mode != "synchronous" {
					p, err := c.StartSummary(b.Context(), m, "", history)
					if err != nil {
						b.Fatal(err)
					}
					<-p.Done()
					background++
					c.Candidate = p
					if mode == "invalidated" {
						c.Scope.Source = "new"
					}
				}
				before := m.calls.Load()
				b.StartTimer()
				out, err := c.Fit(b.Context(), m, "", history, nil)
				b.StopTimer()
				if err != nil {
					b.Fatal(err)
				}
				foreground += int(m.calls.Load() - before)
				if c.Candidate != nil && !c.Candidate.Applied() {
					discarded++
				}
				if !strings.Contains(windowText(out[len(out)-1:]), "keep the original directory") {
					wrong++
				}
				b.StartTimer()
			}
			for name, value := range map[string]int{"foreground-calls/op": foreground, "background-calls/op": background, "discarded/op": discarded, "decision-errors/op": wrong} {
				b.ReportMetric(float64(value)/float64(b.N), name)
			}
		})
	}
}

func TestSummaryProjectionCannotMutateForeground(t *testing.T) {
	m := &trialModel{name: "trial"}
	c := summaryTrial()
	history := []model.Message{submission("original")}
	c.Project = func(msgs []model.Message) []model.Message {
		msgs[0].Content[0] = model.TextPart{Text: "redacted"}
		return msgs
	}
	p, err := c.StartSummary(t.Context(), m, "", history)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Cancel()
	<-p.Done()
	if !strings.Contains(windowText(history), "original") {
		t.Fatalf("source modified: %+v", history)
	}
}

func TestSummaryCanceledDuringAssembly(t *testing.T) {
	m := &trialModel{name: "trial"}
	c := summaryTrial()
	history := []model.Message{submission("original")}
	p, err := c.StartSummary(t.Context(), m, "", history)
	if err != nil {
		t.Fatal(err)
	}
	<-p.Done()
	c.Candidate = p
	c.AssembleCompacted = func(candidate []model.Message, _ []int) ([]model.Message, error) {
		p.Cancel()
		return candidate, nil
	}
	if _, err := c.Fit(t.Context(), m, "", history, nil); err != nil || p.Applied() || m.calls.Load() != 2 {
		t.Fatalf("canceled candidate applied=%t calls=%d err=%v", p.Applied(), m.calls.Load(), err)
	}
}

func TestSummaryProjectionMatchesAcrossPhases(t *testing.T) {
	h := []model.Message{
		model.NewUserMessage("check", model.FilePart{Filename: "shot.png", MediaType: "image/png", Data: []byte("pixels")}),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ReasoningPart{Text: "private"}}},
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ReasoningPart{Text: "private"}, model.TextPart{Text: "answer"}}},
	}
	c := summaryTrial()
	c.Project = func(messages []model.Message) []model.Message {
		if len(messages) > 1 && messages[1].Role == model.MessageRoleAssistant {
			for _, part := range messages[0].Content {
				if _, ok := model.AsMessagePart[model.FilePart](part); ok {
					t.Error("summary exposed media before projection")
				}
			}
		}
		return messages
	}
	var calls []model.Call
	m := recordingSummaryModel{LanguageModel: summaryModel{}, generate: func(call model.Call) (*model.Response, error) {
		calls = append(calls, call)
		return trialSummary("done"), nil
	}}
	p, err := c.StartSummary(t.Context(), m, "", h)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Cancel()
	if _, err := p.Result(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Fit(t.Context(), m, "", h, nil); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !reflect.DeepEqual(calls[0].Prompt, calls[1].Prompt) || len(calls[0].Prompt) != 3 || len(calls[0].Prompt[1].Content) != 1 || !strings.Contains(windowText(calls[0].Prompt), "shot.png") || len(h[2].Content) != 2 {
		t.Fatal("summary phases used different projections or modified history")
	}
}
