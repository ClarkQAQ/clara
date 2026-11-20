package agent

import (
	"context"
	"encoding/json"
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

func TestMemoryMaintenanceThroughFileTools(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	index := s.Blobs.Scope(blob.Index)
	if err := index.Write(ctx, "one", "/orion.md", []byte("Orion 每周一备份\n"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	writeTestMemory(t, s, "偏好简短回答")

	toolCall := func(name string, args map[string]any) model.StreamResponse {
		t.Helper()
		input, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return residentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: name + "-fixture", ToolCallName: name, ToolCallInput: string(input)},
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		)
	}
	run := func(input string, tools func(model.Call, int) model.StreamResponse) {
		t.Helper()
		chat := ordinaryTest(t, s)
		s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
			return tools(call, step), nil
		}}
		submitTest(t, s, chat.ID, input, "steer")
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
	}
	assertSearch := func(query, path, snippet string) {
		t.Helper()
		page, err := index.SearchIndex(ctx, "one", "/", query, "")
		if err != nil || len(page.Files) != 1 || page.Files[0].Path != path || !strings.Contains(page.Files[0].Snippet, snippet) {
			t.Fatalf("search for %q: %+v, %v", query, page, err)
		}
	}

	run("更正 Orion 备份日为周四，并记在原主题下", func(call model.Call, step int) model.StreamResponse {
		switch step {
		case 1:
			return toolCall("search", map[string]any{"query": "Orion", "path": "local:///mnt/index"})
		case 2:
			requirePromptText(t, memoryToolResult(t, call, "search"), "local:///mnt/index/orion.md")
			return toolCall("read", map[string]any{"path": "local:///mnt/index/orion.md", "anchored": true})
		case 3:
			result := memoryToolResult(t, call, "read")
			requirePromptText(t, result, "1:Orion 每周一备份")
			header, _, _ := strings.Cut(result, "\n")
			return toolCall("edit", map[string]any{"input": header + "\nPUT 1.=1:\n+Orion 每周四备份"})
		default:
			return residentTextStream("已更正备份日。")
		}
	})
	assertSearch("Orion", "/orion.md", "每周四备份")
	page, err := index.SearchIndex(ctx, "one", "/", "每周一备份", "")
	if err != nil || len(page.Files) != 0 {
		t.Fatalf("obsolete backup schedule remains indexed: %+v, %v", page, err)
	}

	run("请记住 Atlas 归档保留 14 天", func(call model.Call, step int) model.StreamResponse {
		switch step {
		case 1:
			return toolCall("search", map[string]any{"query": "Atlas", "path": "local:///mnt/index"})
		case 2:
			var result struct{ Hits []any }
			if err := json.Unmarshal([]byte(memoryToolResult(t, call, "search")), &result); err != nil || len(result.Hits) != 0 {
				t.Fatalf("new topic search: %+v, %v", result, err)
			}
			return toolCall("write", map[string]any{"path": "/mnt/index/atlas.md", "content": "Atlas 归档保留 14 天\n"})
		default:
			return residentTextStream("已保存归档保留时间。")
		}
	})
	assertSearch("Atlas", "/atlas.md", "保留 14 天")

	before, err := index.ListIndex(ctx, "one", "/", "")
	if err != nil || len(before.Files) != 2 {
		t.Fatalf("expected two topic documents: %+v, %v", before, err)
	}
	run("只回答这一次，2 加 3 等于多少？", func(_ model.Call, _ int) model.StreamResponse {
		return residentTextStream("5")
	})
	after, err := index.ListIndex(ctx, "one", "/", "")
	if err != nil || len(after.Files) != len(before.Files) {
		t.Fatalf("one-off reply changed the topic listing: %+v, %v", after, err)
	}
	for i, file := range before.Files {
		if after.Files[i].Path != file.Path || after.Files[i].Revision != file.Revision {
			t.Fatalf("one-off reply changed %s", file.Path)
		}
	}
	body, err := s.Blobs.Scope(blob.Memory).Read(ctx, "one", blob.MemoryPath)
	if err != nil || string(body) != "偏好简短回答" {
		t.Fatalf("one-off reply changed important memory: %q, %v", body, err)
	}
}

func memoryToolResult(t *testing.T, call model.Call, name string) string {
	t.Helper()
	for _, message := range call.Prompt {
		for _, part := range message.Content {
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok || result.ToolCallID != name+"-fixture" {
				continue
			}
			if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output); ok {
				return text.Text
			}
			t.Fatalf("unexpected %s result: %+v", name, result.Output)
		}
	}
	t.Fatalf("missing %s result", name)
	return ""
}
