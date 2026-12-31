package agenttest

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"clara/internal/selected/agent/cloud/demo"
	"clara/pkg/model"
)

type CapturedPromptModel struct {
	demo.Fixture
	mu    sync.Mutex
	Calls []model.Call
	Reply func(context.Context, model.Call, int) (model.StreamResponse, error)
}

func (m *CapturedPromptModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	m.mu.Lock()
	m.Calls = append(m.Calls, call)
	step := len(m.Calls)
	m.mu.Unlock()
	if m.Reply != nil {
		return m.Reply(ctx, call, step)
	}
	return m.Fixture.Stream(ctx, call)
}

func PromptLayerText(call model.Call, role model.MessageRole) string {
	var text strings.Builder
	for _, message := range call.Prompt {
		if message.Role != role {
			continue
		}
		for _, part := range message.Content {
			if value, ok := model.AsMessagePart[model.TextPart](part); ok {
				text.WriteString(value.Text)
				text.WriteByte('\n')
			}
		}
	}
	return text.String()
}

func AvailableTools(call model.Call) []model.Tool {
	if call.ScriptTools != nil {
		return call.ScriptTools
	}
	return call.Tools
}

func PromptTool(call model.Call, name string) bool {
	return slices.ContainsFunc(AvailableTools(call), func(tool model.Tool) bool { return tool.GetName() == name })
}

func CheckDirectTools(t *testing.T, call model.Call, want ...string) {
	t.Helper()
	got := make([]string, len(call.Tools))
	for i, item := range call.Tools {
		got[i] = item.GetName()
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("direct tools = %v, want %v", got, want)
	}
}

func RequirePromptText(t *testing.T, layer string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(layer, text) {
			t.Errorf("missing %q in prompt layer", text)
		}
	}
}

func RequireDeveloperPrefix(t *testing.T, call model.Call) string {
	t.Helper()
	if len(call.Prompt) == 0 || call.Prompt[0].Role != model.MessageRoleDeveloper || len(call.Prompt[0].Content) != 1 {
		t.Fatal("model request lacks a single leading developer instruction")
	}
	for _, message := range call.Prompt[1:] {
		if message.Role == model.MessageRoleDeveloper || message.Role == model.MessageRoleSystem {
			t.Fatalf("unexpected %s instruction after the first message", message.Role)
		}
	}
	text, ok := model.AsMessagePart[model.TextPart](call.Prompt[0].Content[0])
	if !ok || strings.TrimSpace(text.Text) == "" {
		t.Fatal("leading developer instruction has no text")
	}
	return text.Text
}

type PromptBudgetModel struct {
	CapturedPromptModel
	Window     int64
	Summary    bool
	SawMemory  bool
	SawPending bool
}

func (m *PromptBudgetModel) ModelLimits() (int64, int64, []string) {
	return m.Window, 100, []string{"text"}
}

func (m *PromptBudgetModel) Generate(_ context.Context, call model.Call) (*model.Response, error) {
	m.Summary = strings.Contains(PromptLayerText(call, model.MessageRoleAssistant), "old-context-marker")
	user := PromptLayerText(call, model.MessageRoleUser)
	m.SawMemory = strings.Contains(user, "obsolete-memory-marker")
	m.SawPending = strings.Contains(user, "current input marker")
	return demo.DemoText("compressed handoff"), nil
}

func RequireStableRequestPrefix(t *testing.T, before, after model.Call) {
	t.Helper()
	encode := func(value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if encode(before.Tools) != encode(after.Tools) {
		t.Fatal("mode switch changed model tool definitions")
	}
	if len(after.Prompt) < len(before.Prompt) {
		t.Fatal("mode switch shortened the prompt")
	}
	for i, message := range before.Prompt {
		if encode(message) != encode(after.Prompt[i]) {
			t.Fatalf("mode switch changed message %d in the existing prompt", i)
		}
	}
}
