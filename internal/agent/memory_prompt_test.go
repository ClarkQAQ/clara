package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent/agentcontext"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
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
	writeTestMemory(t, s, strings.Repeat("长期记忆\n", 5200)+"remember-first")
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

func TestImportantMemoryRestoresLegacySnapshotsOnResume(t *testing.T) {
	const notice = "\n[File truncated; read the source for more.]"
	const restoredTail = "迁移后的完整记忆"
	const newerMemory = "newer revision marker"
	prefix := strings.Repeat("x", (64<<10)-1)
	full := prefix + restoredTail
	truncated, err := renderMemoryFile([]byte(prefix + notice))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		window  bool
		changed bool
	}{
		{name: "saved window", window: true},
		{name: "pending input"},
		{name: "different file revision", changed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			chat := ordinaryTest(t, s)
			writeTestMemory(t, s, "earlier memory marker")
			submitTest(t, s, chat.ID, "earlier batch input", "steer")
			j := nextJob(t, s, chat.ID)
			state, err := s.begin(ctx, j)
			if err != nil || state == nil {
				t.Fatalf("begin turn: %v", err)
			}
			receive := func() {
				t.Helper()
				if input, err := s.receive(ctx, j, state); err != nil || len(input) != 1 {
					t.Fatalf("receive input: %d messages, %v", len(input), err)
				}
			}
			receive()
			writeTestMemory(t, s, full)
			submitTest(t, s, chat.ID, "legacy batch input", "steer")
			receive()
			if len(state.PendingMemory) != 2 {
				t.Fatalf("received %d memory snapshots", len(state.PendingMemory))
			}
			state.PendingMemory[1].Text = truncated
			if test.window {
				p := requestPrompt{memory: state.PendingMemory}
				_, window, err := p.prepareWindow(state.History, prompt.Window{})
				if err != nil {
					t.Fatal(err)
				}
				state.PromptWindow, err = window.Marshal()
				if err != nil {
					t.Fatal(err)
				}
				state.PendingMemory = nil
			}
			if err := s.save(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			if test.changed {
				writeTestMemory(t, s, newerMemory)
			}
			language := &capturedPromptModel{}
			s.Model = language
			if err := s.run(ctx, j); err != nil || len(language.calls) != 1 {
				t.Fatalf("resume turn: %d model calls, %v", len(language.calls), err)
			}
			call := language.calls[0]
			requireMemoryImmediatelyBefore(t, call, "earlier memory marker", "earlier batch input")
			user := promptLayerText(call, model.MessageRoleUser)
			if test.changed {
				requireMemoryImmediatelyBefore(t, call, notice, "legacy batch input")
				if strings.Contains(user, restoredTail) || strings.Contains(user, newerMemory) {
					t.Fatal("resuming replaced the memory captured for an earlier input")
				}
			} else {
				requireMemoryImmediatelyBefore(t, call, restoredTail, "legacy batch input")
				if !strings.Contains(user, full) || strings.Contains(user, notice) {
					t.Fatal("resuming did not restore the original memory in full")
				}
			}
			submitTest(t, s, chat.ID, "next batch input", "steer")
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil || len(language.calls) != 2 {
				t.Fatalf("continue conversation: %d model calls, %v", len(language.calls), err)
			}
			if test.changed {
				requireMemoryImmediatelyBefore(t, language.calls[1], newerMemory, "next batch input")
			} else if strings.Count(promptLayerText(language.calls[1], model.MessageRoleUser), restoredTail) != 1 {
				t.Fatal("the restored memory was duplicated or missing on the next input")
			}
		})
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
	requireMemoryImmediatelyBefore(t, call, "saved-persona", "saved input")
	if strings.Count(promptLayerText(call, model.MessageRoleUser), "saved-persona") != 1 {
		t.Fatal("branch did not retain exactly one copy of its historical revision")
	}

	if err := s.Fold(ctx, "one", chat.ID); err != nil {
		t.Fatal(err)
	}
	writeTestMemory(t, s, "updated-after-fold")
	call = run(chat.ID, "folded input")
	requireMemoryImmediatelyBefore(t, call, "updated-after-fold", "folded input")
}

func TestTemporaryChatPersonalizationSurvivesSavingAndRecovery(t *testing.T) {
	for _, scenario := range []struct {
		name           string
		personalize    *bool
		includeMemory  bool
		includeAccount bool
	}{
		{name: "enabled", personalize: new(true), includeMemory: true, includeAccount: true},
		{name: "disabled", personalize: new(false)},
		{name: "legacy", includeAccount: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			chat, err := s.CreateConversationWithFallback(ctx, "one", "Temporary personalization", "", false, "", "", true, nil,
				ConversationCreationOptions{PlanMode: new(false), TemporaryPersonalization: scenario.personalize})
			if err != nil {
				t.Fatal(err)
			}
			writeTestMemory(t, s, "account-personalization-memory")
			write := func(scope blob.Scope, path, text string) {
				t.Helper()
				if err := s.Blobs.Scope(scope).Write(ctx, "one", path, []byte(text), 0600, true, true); err != nil {
					t.Fatal(err)
				}
			}
			write(blob.Instructions, blob.InstructionsPath, "account-personalization-rule")
			write(blob.Space, "/AGENTS.md", "workspace-local-rule")
			if _, err := s.Blobs.CreateLibraryNode(ctx, "one", "folder", "testing", "root"); err != nil {
				t.Fatal(err)
			}
			folder, err := s.Blobs.Stat(ctx, "one", "/testing")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Blobs.CreateSkill(ctx, "one", folder.ID, "catalog-skill", []byte("---\nname: catalog-skill\ndescription: A test skill\n---\nExplicit skill content")); err != nil {
				t.Fatal(err)
			}

			const input = "temporary message with Explicit skill content"
			draft := "temporary message"
			if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: input, Draft: &draft,
				Skills: []ComposerSkill{{Name: "catalog-skill", Path: "local:///mnt/testing/catalog-skill/SKILL.md"}}}); err != nil {
				t.Fatal(err)
			}
			j := nextJob(t, s, chat.ID)
			if state, err := s.begin(ctx, j); err != nil || state == nil {
				t.Fatalf("begin temporary run: %+v, %v", state, err)
			}
			if _, err := s.SaveTemporaryConversation(ctx, "one", chat.ID); err != nil {
				t.Fatal(err)
			}
			inspected, _, err := s.readContextInspection(ctx, "one", chat.ID, nil, nil, &ContextInspection{})
			if err != nil || !inspected.temporary || inspected.importantMemoryAllowed() != scenario.includeMemory ||
				inspected.personalizationAllowed() != scenario.includeAccount {
				t.Fatalf("context inspection lost temporary settings: %+v, %v", inspected, err)
			}
			namespace := s.workspaceNamespace(inspected)
			for _, path := range []string{agentfs.MemoryPath} {
				if _, err := namespace.Stat(ctx, path); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("temporary memory path %s is visible: %v", path, err)
				}
			}
			if body, err := namespace.Read(ctx, agentfs.InstructionsPath); scenario.includeAccount {
				if err != nil || string(body) != "account-personalization-rule" {
					t.Fatalf("missing account instruction mount: %q, %v", body, err)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("account instruction mount is visible: %q, %v", body, err)
			}
			language := &capturedPromptModel{reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
				return residentTextStream("Done"), nil
			}}
			s.Model = language
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(language.calls) != 1 {
				t.Fatalf("model calls after recovery: %d", len(language.calls))
			}
			call := language.calls[0]
			user := promptLayerText(call, model.MessageRoleUser)
			developer := promptLayerText(call, model.MessageRoleDeveloper)
			for _, marker := range []struct {
				text, source string
				present      bool
			}{
				{"account-personalization-memory", user, scenario.includeMemory},
				{"account-personalization-rule", user, scenario.includeAccount},
				{`"catalog-skill" (source: local:///mnt/testing/catalog-skill/SKILL.md)`, user, scenario.includeAccount},
				{"workspace-local-rule", user, true},
				{input, user, true},
				{"local:///mnt/index", developer, false},
				{"<account_memory>", developer, scenario.includeMemory},
			} {
				if strings.Contains(marker.source, marker.text) != marker.present {
					t.Errorf("prompt presence of %q want %t", marker.text, marker.present)
				}
			}
			if scenario.includeMemory {
				requireMemoryImmediatelyBefore(t, call, "account-personalization-memory", input)
			}

			writeTestMemory(t, s, "memory-after-save")
			submitTest(t, s, chat.ID, "saved follow-up", "steer")
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(language.calls) != 2 {
				t.Fatalf("model calls after follow-up: %d", len(language.calls))
			}
			call = language.calls[1]
			requireMemoryImmediatelyBefore(t, call, "memory-after-save", "saved follow-up")
			if !strings.Contains(promptLayerText(call, model.MessageRoleUser), "account-personalization-rule") {
				t.Fatal("saved chat lost the account instructions")
			}
		})
	}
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
	index := s.Blobs.Scope(blob.Space)
	if err := index.Write(ctx, "one", "/orion.md", []byte("---\ntype: memory\ntitle: orion\n---\nOrion \u6bcf\u5468\u4e00\u5907\u4efd\n"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	writeTestMemory(t, s, "\u504f\u597d\u7b80\u77ed\u56de\u7b54")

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
	roots := []blob.SearchRoot{{Account: "one", Scope: blob.Space, Path: "/", Virtual: "/", Type: "memory"}}
	assertSearch := func(query, path, content string) {
		t.Helper()
		page, err := s.Blobs.SearchNodes(ctx, "one", roots, query, "", 12)
		if err != nil || len(page.Hits) != 1 || page.Hits[0].Path != path || page.Hits[0].Snippet != "" {
			t.Fatalf("search for %q: %+v, %v", query, page, err)
		}
		if body, err := index.Read(ctx, "one", path); err != nil || !strings.Contains(string(body), content) {
			t.Fatalf("read %q: %s, %v", path, body, err)
		}
	}

	run("\u66f4\u6b63 Orion \u5907\u4efd\u65e5\u4e3a\u5468\u56db\uff0c\u5e76\u8bb0\u5728\u539f\u4e3b\u9898\u4e0b", func(call model.Call, step int) model.StreamResponse {
		switch step {
		case 1:
			return toolCall("search", map[string]any{"query": "Orion", "type": "memory"})
		case 2:
			requirePromptText(t, memoryToolResult(t, call, "search"), "local:///mnt/orion.md")
			return toolCall("read", map[string]any{"path": "local:///mnt/orion.md", "anchored": true})
		case 3:
			result := memoryToolResult(t, call, "read")
			requirePromptText(t, result, "5:Orion \u6bcf\u5468\u4e00\u5907\u4efd")
			header, _, _ := strings.Cut(result, "\n")
			return toolCall("edit", map[string]any{"input": header + "\nPUT 5.=5:\n+Orion \u6bcf\u5468\u56db\u5907\u4efd"})
		default:
			return residentTextStream("\u5df2\u66f4\u6b63\u5907\u4efd\u65e5\u3002")
		}
	})
	assertSearch("Orion", "/orion.md", "\u6bcf\u5468\u56db\u5907\u4efd")
	if page, err := s.Blobs.SearchNodes(ctx, "one", roots, "Orion weekly", "", 12); err != nil || len(page.Hits) != 0 {
		t.Fatalf("unexpected hit: %+v %v", page, err)
	}

	run("\u8bf7\u8bb0\u4f4f Atlas \u5f52\u6863\u4fdd\u7559 14 \u5929", func(call model.Call, step int) model.StreamResponse {
		switch step {
		case 1:
			return toolCall("search", map[string]any{"query": "Atlas", "type": "memory"})
		case 2:
			var result struct{ Hits []any }
			if err := json.Unmarshal([]byte(memoryToolResult(t, call, "search")), &result); err != nil || len(result.Hits) != 0 {
				t.Fatalf("new topic search: %+v, %v", result, err)
			}
			return toolCall("write", map[string]any{"path": "/mnt/atlas.md", "content": "---\ntype: memory\ntitle: atlas\n---\nAtlas \u5f52\u6863\u4fdd\u7559 14 \u5929\n"})
		default:
			return residentTextStream("\u5df2\u4fdd\u5b58\u5f52\u6863\u4fdd\u7559\u65f6\u95f4\u3002")
		}
	})
	assertSearch("Atlas", "/atlas.md", "\u4fdd\u7559 14 \u5929")

	before, err := s.Blobs.SearchNodes(ctx, "one", roots, "", "", 12)
	if err != nil || len(before.Hits) != 2 {
		t.Fatalf("expected two topic documents: %+v, %v", before, err)
	}
	run("\u53ea\u56de\u7b54\u8fd9\u4e00\u6b21\uff0c2 \u52a0 3 \u7b49\u4e8e\u591a\u5c11\uff1f", func(_ model.Call, _ int) model.StreamResponse {
		return residentTextStream("5")
	})
	after, err := s.Blobs.SearchNodes(ctx, "one", roots, "", "", 12)
	if err != nil || len(after.Hits) != len(before.Hits) {
		t.Fatalf("one-off reply changed the topic listing: %+v, %v", after, err)
	}
	for i, file := range before.Hits {
		if after.Hits[i].Path != file.Path || after.Hits[i].Modified != file.Modified {
			t.Fatalf("one-off reply changed %s", file.Path)
		}
	}
	body, err := s.Blobs.Scope(blob.Memory).Read(ctx, "one", blob.MemoryPath)
	if err != nil || string(body) != "\u504f\u597d\u7b80\u77ed\u56de\u7b54" {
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
