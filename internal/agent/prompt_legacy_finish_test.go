package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/agentcontext"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestLegacyFinishCallsAreRemovedOnlyFromModelRequests(t *testing.T) {
	ctx := t.Context()
	first := model.NewUserMessage("first input")
	assistant, results := legacyFinishExchange("first")
	last := model.NewUserMessage("next input")
	reusedID := model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "silent-only", ToolName: "list", Input: "{}"},
	}}
	reusedResult := model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
		promptToolResult("silent-only", "unrelated result"),
	}}
	history := []model.Message{
		first, assistant, results,
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ToolCallPart{ToolCallID: "silent-only", ToolName: finishSilentlyToolName, Input: "{}"},
		}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{promptToolResult("silent-only", "silent-only result")}},
		last, reusedID, reusedResult,
	}
	snapshot := promptHistoryJSON(t, history)
	p := requestPrompt{}
	prepared, err := p.prepare(ctx, nil, history, prompt.Window{}, false)
	if err != nil {
		t.Fatal(err)
	}
	wantAssistant, wantResults := assistant, results
	wantAssistant.Content, wantResults.Content = assistant.Content[1:], results.Content[1:]
	want := []model.Message{first, wantAssistant, wantResults, last, reusedID, reusedResult}
	if !reflect.DeepEqual(prepared.Messages, want) {
		t.Fatalf("model history = %s, want %s", promptHistoryJSON(t, prepared.Messages), promptHistoryJSON(t, want))
	}
	inspected, _, err := p.prepareWindow(history, prompt.Window{})
	if err != nil || prepared.History != nil || promptHistoryJSON(t, history) != snapshot ||
		promptHistoryJSON(t, inspected) != snapshot {
		t.Fatalf("projection changed history or inspection: %v", err)
	}
	window, err := prompt.LoadWindow(prepared.ContextState)
	if err != nil || !window.Matches(history) {
		t.Fatalf("window does not match durable history: %v", err)
	}
}

func TestCompactionProjectsLegacyFinishCallsAndRetainsUserMessages(t *testing.T) {
	ctx := t.Context()
	oldAssistant, oldResults := legacyFinishExchange("old")
	recentAssistant, recentResults := legacyFinishExchange("recent")
	history := []model.Message{
		model.NewUserMessage("old input"), oldAssistant, oldResults,
		model.NewUserMessage("recent input"), recentAssistant, recentResults,
	}
	var transcript string
	language := legacyFinishCompactionModel{capture: func(call model.Call) {
		transcript = promptHistoryJSON(t, call.Prompt)
	}}
	p := requestPrompt{}
	prepared, err := p.prepare(ctx, language, history, prompt.Window{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if transcript == "" || strings.Contains(transcript, finishSilentlyToolName) || strings.Contains(transcript, "old silent result") ||
		strings.Contains(transcript, "recent silent result") || !strings.Contains(transcript, "old assistant text") ||
		!strings.Contains(transcript, "old ordinary result") || !strings.Contains(transcript, "recent assistant text") ||
		!strings.Contains(transcript, "recent ordinary result") {
		t.Fatalf("unexpected compaction transcript: %s", transcript)
	}
	request := promptHistoryJSON(t, prepared.Messages)
	if strings.Contains(request, finishSilentlyToolName) || strings.Contains(request, "recent silent result") ||
		strings.Contains(request, "recent assistant text") || strings.Contains(request, "recent ordinary result") ||
		!strings.Contains(request, "Old conversation summary.") {
		t.Fatalf("unexpected compacted model request: %s", request)
	}
	if len(prepared.History) != 3 || !reflect.DeepEqual(prepared.History[:2], []model.Message{history[0], history[3]}) ||
		prepared.History[2].Metadata == nil || prepared.History[2].Metadata.Kind != "handoff" {
		t.Fatalf("compaction changed retained history: %s", promptHistoryJSON(t, prepared.History))
	}
	window, err := prompt.LoadWindow(prepared.ContextState)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := p.prepare(ctx, nil, prepared.History, window, false)
	if err != nil || !reflect.DeepEqual(reloaded.Messages, prepared.Messages) {
		t.Fatalf("reloaded model request differs from compacted request: %v", err)
	}
}

func TestContextInspectionKeepsLegacyFinishCallsInRawMessagePage(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	input := model.NewUserMessage("input")
	assistant, results := legacyFinishExchange("saved")
	load := func(history []model.Message) ContextInspection {
		t.Helper()
		raw := []byte(promptHistoryJSON(t, history))
		if err := s.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(raw).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		inspection, err := s.InspectContext(ctx, "one", c.ID, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return inspection
	}
	withLegacy := load([]model.Message{input, assistant, results})
	if withLegacy.MessageCount != 3 || len(withLegacy.Messages) != 3 ||
		withLegacy.Messages[1].Parts[0].ToolName != finishSilentlyToolName ||
		withLegacy.Messages[2].Parts[0].ToolName != finishSilentlyToolName {
		t.Fatalf("inspection lost the raw legacy exchange: %+v", withLegacy.Messages)
	}
	assistant.Content, results.Content = assistant.Content[1:], results.Content[1:]
	withoutLegacy := load([]model.Message{input, assistant, results})
	if withLegacy.InputTokens != withoutLegacy.InputTokens || withLegacy.HistoryTokens != withoutLegacy.HistoryTokens {
		t.Fatalf("inspection counted tokens for the legacy exchange: %d/%d, %d/%d",
			withLegacy.InputTokens, withoutLegacy.InputTokens, withLegacy.HistoryTokens, withoutLegacy.HistoryTokens)
	}
}

func TestManualCompactionProjectsLegacyFinishCalls(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	oldAssistant, oldResults := legacyFinishExchange("old")
	recentAssistant, recentResults := legacyFinishExchange("recent")
	history := []model.Message{
		model.NewUserMessage("old input"), oldAssistant, oldResults,
		model.NewUserMessage("recent input"), recentAssistant, recentResults,
	}
	var transcript string
	s.Model = legacyFinishCompactionModel{capture: func(call model.Call) {
		transcript = promptHistoryJSON(t, call.Prompt)
	}}
	compacted, err := s.compactHistory(ctx, &ent.Conversation{AccountID: "one"}, "", history)
	if err != nil {
		t.Fatal(err)
	}
	if transcript == "" || strings.Contains(transcript, finishSilentlyToolName) || strings.Contains(transcript, "old silent result") ||
		!strings.Contains(transcript, "old assistant text") || !strings.Contains(transcript, "old ordinary result") {
		t.Fatalf("unexpected manual compaction transcript: %s", transcript)
	}
	if len(compacted) != 3 || !reflect.DeepEqual(compacted[:2], []model.Message{history[0], history[3]}) ||
		compacted[2].Metadata == nil || compacted[2].Metadata.Kind != "handoff" {
		t.Fatalf("manual compaction changed retained history: %s", promptHistoryJSON(t, compacted))
	}
}

func TestCompactionDescribesMediaAndKeepsPendingInput(t *testing.T) {
	const imageData = "media-bytes"
	old := model.NewUserMessage("old input", model.FilePart{Filename: "old.png", Data: []byte(imageData), MediaType: "image/png"})
	assistant := model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "preview", ToolName: "image_view", Input: "{}"},
	}}
	result := model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
		model.ToolResultPart{ToolCallID: "preview", Output: model.ToolResultOutputContentMedia{Data: imageData, MediaType: "image/png", Text: "image result"}},
	}}
	pending := model.NewUserMessage("pending input", model.FilePart{Filename: "pending.png", Data: []byte(imageData), MediaType: "image/png"})
	history := []model.Message{old, assistant, result, pending}
	snapshot := promptHistoryJSON(t, history)
	assertSummary := func(call model.Call) {
		t.Helper()
		transcript := promptHistoryJSON(t, call.Prompt)
		requirePromptText(t, transcript, "[Attachment: old.png (image/png)]", "[Media: image/png] image result")
		if !demoSummaryRequest(call) || strings.Contains(transcript, imageData) {
			t.Fatalf("invalid summary request: %s", transcript)
		}
		for _, message := range call.Prompt {
			for _, part := range message.Content {
				if _, ok := model.AsMessagePart[model.FilePart](part); ok {
					t.Fatal("summary contains a file")
				}
				if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
					if _, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output); ok {
						t.Fatal("summary contains media from a tool result")
					}
				}
			}
		}
	}
	lang := legacyFinishCompactionModel{capture: func(call model.Call) {
		assertSummary(call)
		if strings.Contains(promptHistoryJSON(t, call.Prompt), "pending input") {
			t.Fatal("summary includes unsent input")
		}
	}}
	p := requestPrompt{pendingInputs: 1}
	prepared, err := p.prepare(t.Context(), lang, history, prompt.Window{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.History) != 3 || prepared.History[1].Metadata == nil || prepared.History[1].Metadata.Kind != "handoff" ||
		!reflect.DeepEqual(prepared.History[2], pending) || promptHistoryJSON(t, history) != snapshot {
		t.Fatalf("compaction changed the unsent input or source history: %s", promptHistoryJSON(t, prepared.History))
	}
	s := testService(t)
	s.Model = legacyFinishCompactionModel{capture: assertSummary}
	if _, err := s.compactHistory(t.Context(), &ent.Conversation{AccountID: "one"}, "", history[:3]); err != nil {
		t.Fatal(err)
	}
}

func legacyFinishExchange(label string) (model.Message, model.Message) {
	silent, ordinary, provider := label+"-silent", label+"-ordinary", label+"-provider"
	return model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: silent, ToolName: finishSilentlyToolName, Input: "{}"},
		model.TextPart{Text: label + " assistant text"},
		model.ToolCallPart{ToolCallID: ordinary, ToolName: "list", Input: "{}"},
		model.ToolCallPart{ToolCallID: provider, ToolName: "web_search", Input: "{}", ProviderExecuted: true},
		model.ToolResultPart{ToolCallID: provider, Output: model.ToolResultOutputContentText{Text: label + " provider result"}, ProviderExecuted: true},
	}}, model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
		promptToolResult(silent, label+" silent result"),
		promptToolResult(ordinary, label+" ordinary result"),
	}}
}

func promptToolResult(id, text string) model.ToolResultPart {
	return model.ToolResultPart{ToolCallID: id, Output: model.ToolResultOutputContentText{Text: text}}
}

func promptHistoryJSON(t *testing.T, history []model.Message) string {
	t.Helper()
	raw, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type legacyFinishCompactionModel struct {
	quietModel
	capture func(model.Call)
}

func (m legacyFinishCompactionModel) Generate(_ context.Context, call model.Call) (*model.Response, error) {
	m.capture(call)
	return demoText("Old conversation summary."), nil
}
