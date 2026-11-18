package agent

import (
	"context"
	"strings"
	"testing"

	"clara-cloud/ent/agentcontext"
	"clara-cloud/internal/blob"
	"clara-code/pkg/model"
)

func writeTestMemory(t *testing.T, service *Service, value string) {
	t.Helper()
	if err := service.Blobs.Scope(blob.Memory).Write(t.Context(), "one", blob.MemoryPath, []byte(value), 0600, false, true); err != nil {
		t.Fatal(err)
	}
}

func requireMemoryImmediatelyBefore(t *testing.T, call model.Call, memory, input string) {
	t.Helper()
	for i, message := range call.Prompt {
		if !strings.Contains(promptLayerText(model.Call{Prompt: []model.Message{message}}, model.MessageRoleUser), input) {
			continue
		}
		if i == 0 || strings.Contains(promptLayerText(model.Call{Prompt: []model.Message{message}}, model.MessageRoleUser), memory) {
			t.Fatalf("memory was merged into input %q", input)
		}
		for _, part := range call.Prompt[i-1].Content {
			text, ok := model.AsMessagePart[model.TextPart](part)
			if ok && strings.Contains(text.Text, "# MEMORY.md") && strings.Contains(text.Text, memory) {
				return
			}
		}
		t.Fatalf("memory %q was not immediately before input %q", memory, input)
	}
	t.Fatalf("model did not receive %q", input)
}

func TestImportantMemoryOnlyChangesAtInputBoundaries(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	writeTestMemory(t, s, "remember-first")
	language := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			writeTestMemory(t, s, "remember-second")
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "memory-test-plan", ToolCallName: "update_plan", ToolCallInput: `{"plan":[{"step":"look around","status":"in_progress"}]}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return residentTextStream("finished"), nil
	}}
	s.Model = language
	run := func(input string) {
		t.Helper()
		submitTest(t, s, chat.ID, input, "steer")
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
	}
	run("initial input")
	run("renewed input")
	writeTestMemory(t, s, "remember-second")
	run("unchanged input")
	writeTestMemory(t, s, "")
	run("cleared input")
	if len(language.calls) != 5 {
		t.Fatalf("expected five model calls, got %d", len(language.calls))
	}
	requireMemoryImmediatelyBefore(t, language.calls[0], "remember-first", "initial input")
	if user := promptLayerText(language.calls[1], model.MessageRoleUser); strings.Count(user, "remember-first") != 1 || strings.Contains(user, "remember-second") {
		t.Fatalf("tools changed the current memory snapshot: %s", user)
	}
	requireMemoryImmediatelyBefore(t, language.calls[2], "remember-second", "renewed input")
	if user := promptLayerText(language.calls[3], model.MessageRoleUser); strings.Count(user, "remember-second") != 1 {
		t.Fatalf("unchanged memory had a duplicate context entry: %s", user)
	}
	requireMemoryImmediatelyBefore(t, language.calls[4], "MEMORY.md is now empty", "cleared input")
}

func TestImportantMemoryRecoversInputBatchesWithTheirSnapshots(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	writeTestMemory(t, s, "snapshot-first")
	submitTest(t, s, chat.ID, "first batch input", "steer")
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("start run: %+v, %v", state, err)
	}
	if input, err := s.receive(ctx, j, state); err != nil || len(input) != 1 {
		t.Fatalf("deliver first inputs: %v, %v", input, err)
	}
	writeTestMemory(t, s, "snapshot-steered")
	submitTest(t, s, chat.ID, "steered first input", "steer")
	submitTest(t, s, chat.ID, "steered second input", "steer")
	if input, err := s.receive(ctx, j, state); err != nil || len(input) != 2 {
		t.Fatalf("deliver steering inputs: %v, %v", input, err)
	}
	writeTestMemory(t, s, "unobserved snapshot")
	language := &capturedPromptModel{}
	s.Model = language
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 1 {
		t.Fatalf("expected one recovered model call, got %d", len(language.calls))
	}
	call := language.calls[0]
	requireMemoryImmediatelyBefore(t, call, "snapshot-first", "first batch input")
	requireMemoryImmediatelyBefore(t, call, "snapshot-steered", "steered first input")
	user := promptLayerText(call, model.MessageRoleUser)
	if strings.Count(user, "snapshot-steered") != 1 || strings.Contains(user, "unobserved snapshot") || !strings.Contains(user, "steered second input") {
		t.Fatalf("recovery replayed the wrong snapshot or omitted an input: %s", user)
	}
	row, err := s.DB.AgentContext.Query().Where(agentcontext.ConversationIDEQ(chat.ID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	history := string(row.History)
	if strings.Contains(history, "snapshot-first") || strings.Contains(history, "snapshot-steered") {
		t.Fatalf("important memory was persisted as conversation history: %s", history)
	}
}

func TestImportantMemoryAfterSavingTemporaryChatAndRebuildingContext(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.CreateTemporaryConversation(ctx, "one", "Temporary memory test", "")
	if err != nil {
		t.Fatal(err)
	}
	writeTestMemory(t, s, "saved-persona")
	language := &capturedPromptModel{}
	s.Model = language
	run := func(id, input string) model.Call {
		t.Helper()
		before := len(language.calls)
		submitTest(t, s, id, input, "steer")
		if err := s.run(ctx, nextJob(t, s, id)); err != nil {
			t.Fatal(err)
		}
		if len(language.calls) != before+1 {
			t.Fatalf("expected one model call for %q", input)
		}
		return language.calls[before]
	}
	call := run(chat.ID, "temporary input")
	if strings.Contains(promptLayerText(call, model.MessageRoleUser), "saved-persona") || promptTool(call, "memory_index") || promptTool(call, "memory_search") {
		t.Fatal("temporary chat received account memory")
	}
	if _, err := s.SaveTemporaryConversation(ctx, "one", chat.ID); err != nil {
		t.Fatal(err)
	}
	call = run(chat.ID, "saved input")
	requireMemoryImmediatelyBefore(t, call, "saved-persona", "saved input")

	branch, err := s.Branch(ctx, "one", chat.ID, "Memory test branch", "")
	if err != nil {
		t.Fatal(err)
	}
	writeTestMemory(t, s, "updated-after-branch")
	call = run(branch.ID, "branch input")
	requireMemoryImmediatelyBefore(t, call, "updated-after-branch", "branch input")
	if strings.Contains(promptLayerText(call, model.MessageRoleUser), "saved-persona") {
		t.Fatal("branch reused the source prompt journal")
	}

	if err := s.Fold(ctx, "one", chat.ID); err != nil {
		t.Fatal(err)
	}
	writeTestMemory(t, s, "updated-after-fold")
	call = run(chat.ID, "folded input")
	requireMemoryImmediatelyBefore(t, call, "updated-after-fold", "folded input")
}

func TestSavingTemporaryChatKeepsActiveRunIsolatedOnRecovery(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.CreateTemporaryConversation(ctx, "one", "Active temporary run", "")
	if err != nil {
		t.Fatal(err)
	}
	writeTestMemory(t, s, "active-persona")
	submitTest(t, s, chat.ID, "temporarily started input", "steer")
	j := nextJob(t, s, chat.ID)
	j.temporary = true
	if state, err := s.begin(ctx, j); err != nil || state == nil {
		t.Fatalf("begin temporary run: %+v, %v", state, err)
	}
	if _, err := s.SaveTemporaryConversation(ctx, "one", chat.ID); err != nil {
		t.Fatal(err)
	}
	language := &capturedPromptModel{}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 1 {
		t.Fatalf("expected one recovered model call, got %d", len(language.calls))
	}
	first := language.calls[0]
	if strings.Contains(promptLayerText(first, model.MessageRoleUser), "active-persona") || promptTool(first, "memory_index") || promptTool(first, "memory_search") {
		t.Fatal("recovered temporary run received account memory")
	}
	submitTest(t, s, chat.ID, "saved next input", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 2 {
		t.Fatalf("expected a new model call after saving, got %d", len(language.calls))
	}
	requireMemoryImmediatelyBefore(t, language.calls[1], "active-persona", "saved next input")
}
