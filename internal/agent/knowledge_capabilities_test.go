package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/knowledge"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func knowledgeFixtureTool(t *testing.T, items []tool.Tool, name string) tool.Tool {
	t.Helper()
	for _, item := range items {
		if item.Info().Name == name {
			return item
		}
	}
	t.Fatalf("missing tool %s", name)
	return nil
}

func TestKnowledgeDefaultCapabilitiesEveryAgentMode(t *testing.T) {
	for _, name := range []string{"ordinary", "clara", "temporary", "isolated", "automation", "plan", "researcher"} {
		t.Run(name, func(t *testing.T) {
			s, space, _ := testKnowledge(t, "\u8d26\u6237\u8d44\u6599\n")
			ctx := t.Context()
			var chat *ent.Conversation
			var err error
			switch name {
			case "clara":
				chat, err = s.Create(ctx, "one", "", true)
			case "temporary":
				chat, err = s.CreateTemporaryConversation(ctx, "one", "", "temporary-fixture")
			case "isolated":
				project := testProject(t, s, "isolated-knowledge")
				chat, err = s.CreateInProject(ctx, "one", "", false, project.ID, "")
			default:
				chat, err = s.Create(ctx, "one", "", false)
			}
			if err != nil {
				t.Fatal(err)
			}
			j := job{account: "one", conversation: chat.ID, kind: string(chat.Kind), temporary: chat.Temporary, plan: name == "plan", turn: "capability-" + name}
			access, err := s.activeKnowledgeAccess(ctx, j)
			if err != nil || !access.enabled {
				t.Fatalf("knowledge unavailable: %+v, %v", access, err)
			}
			tools, _ := s.assembleTools(j)
			if name == "researcher" {
				tools = tool.PlanTools(tools)
			}
			for _, read := range []string{"list", "stat", "search", "read", "list_trash"} {
				knowledgeFixtureTool(t, tools, read)
			}
			for _, item := range tools {
				if isKnowledgeTool(item.Info().Name) {
					t.Fatalf("legacy knowledge tool %s is advertised", item.Info().Name)
				}
				if item.Info().Name == "mkdir" || item.Info().Name == "restore_trash" {
					if name == "researcher" {
						t.Fatalf("researcher received %s", item.Info().Name)
					}
					if j.inPlanMode() && tool.PlanExploration(ctx, item.Info(), model.ToolCall{}) == nil {
						t.Fatalf("planning authorized %s", item.Info().Name)
					}
				}
			}
			if name == "researcher" {
				return
			}
			writer := knowledgeFixtureTool(t, tools, "mkdir")
			if j.inPlanMode() {
				return
			}
			input, _ := json.Marshal(map[string]any{"path": "local://" + agentfs.WikiRoot + "/" + space.ID + "/pages/auto-created"})
			result, err := writer.Run(ctx, model.ToolCall{ID: "create", Name: "mkdir", Input: string(input)})
			if err != nil || result.IsError {
				t.Fatalf("write without a grant failed: %+v, %v", result, err)
			}
			var receipt struct{ Kind string }
			if err := json.Unmarshal([]byte(result.Content), &receipt); err != nil || receipt.Kind != "directory" {
				t.Fatalf("create result: %s, %v", result.Content, err)
			}
		})
	}
}

func TestKnowledgeStorageCreateRecovery(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Knowledge = knowledge.New(s.DB, s.Blobs)
	chat := ordinaryTest(t, s)
	j := job{account: "one", conversation: chat.ID, kind: "ordinary", turn: "create-wiki"}
	tools, _ := s.assembleTools(j)
	tools = workspaceOperationTools(j, tools)
	run := func(call model.ToolCall) string {
		t.Helper()
		result, err := knowledgeFixtureTool(t, tools, call.Name).Run(ctx, call)
		if err != nil || result.IsError {
			t.Fatalf("%s failed: %+v, %v", call.Name, result, err)
		}
		state := &checkpoint{Effects: map[string]bool{call.ID: true}, Staged: []model.Message{
			{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
				model.ToolCallPart{ToolCallID: call.ID, ToolName: call.Name, Input: "{}"},
			}},
		}}
		if err := s.recoverKnowledgeEdits(ctx, j, state); err != nil {
			t.Fatal(err)
		}
		recovered := state.savedToolResult(call.ID).Output
		text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](recovered)
		if !ok || text.Text != result.Content || state.recoverPending() {
			t.Fatalf("%s recovered %+v, want %s", call.Name, recovered, result.Content)
		}
		return text.Text
	}
	space := run(model.ToolCall{ID: "space", Name: "mkdir", Input: `{"kind":"space","path":"/mnt/space/项目资料"}`})
	var created struct {
		SpaceID string `json:"space_id"`
	}
	if err := json.Unmarshal([]byte(space), &created); err != nil || created.SpaceID == "" {
		t.Fatalf("invalid recovered space: %s, %v", space, err)
	}
	run(model.ToolCall{ID: "page", Name: "write", Input: fmt.Sprintf(`{"kind":"page","path":"/mnt/wiki/%s/pages/手册","content":"正文"}`, created.SpaceID)})
}

func TestKnowledgeCrossSpaceEditAndRecovery(t *testing.T) {
	s, preferred, _ := testKnowledge(t, "\u9ed8\u8ba4\u7a7a\u95f4")
	ctx := t.Context()
	other, err := s.Knowledge.CreateSpace(ctx, "one", "\u53e6\u4e00\u7a7a\u95f4", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Knowledge.CreatePage(ctx, "one", other.ID, knowledge.CreatePageInput{Title: "\u76ee\u6807\u9875\u9762", Markdown: "\u8de8\u7a7a\u95f4\u5185\u5bb9\n"})
	if err != nil {
		t.Fatal(err)
	}
	meta := json.RawMessage(fmt.Sprintf(`{"context":{"kind":"knowledge","spaceId":%q}}`, preferred.ID))
	chat, err := s.CreateInProject(ctx, "one", "\u8de8\u7a7a\u95f4", false, "", "", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "\u7f16\u8f91\u53e6\u4e00\u4e2a\u7a7a\u95f4"}); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	file := wikiPageFixturePath(t, s, "one", other.ID, page.ID)
	tools, _ := s.assembleTools(j)
	tools = workspaceOperationTools(j, tools)
	readInput, _ := json.Marshal(map[string]any{"path": file, "anchored": true})
	read, err := knowledgeFixtureTool(t, tools, "read").Run(ctx, model.ToolCall{ID: "read", Name: "read", Input: string(readInput)})
	if err != nil || read.IsError {
		t.Fatalf("cross-space read rejected: %+v, %v", read, err)
	}
	header, _, _ := strings.Cut(read.Content, "\n")
	input, _ := json.Marshal(map[string]any{"input": header + "\nPUT >$:\n+\u65b0\u589e\u5185\u5bb9"})
	result, err := knowledgeFixtureTool(t, tools, "edit").Run(ctx, model.ToolCall{ID: "cross-edit", Name: "edit", Input: string(input)})
	if err != nil || result.IsError {
		t.Fatalf("cross-space edit rejected: %+v, %v", result, err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "cross-edit", ToolName: "edit", Input: "{}"}}}}
	state.Effects = map[string]bool{"cross-edit": true}
	if err := s.recoverKnowledgeEdits(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if len(state.Results["cross-edit"].Content) == 0 || state.recoverPending() {
		t.Fatal("cross-space operation was not recovered")
	}
	updated, err := s.Knowledge.GetPage(ctx, "one", other.ID, page.ID)
	if err != nil || strings.Count(updated.Markdown, "\u65b0\u589e\u5185\u5bb9") != 1 {
		t.Fatalf("edit repeated: %+v, %v", updated, err)
	}
}

func TestResearcherKnowledgeUsesIndependentReadOnlySession(t *testing.T) {
	s, space, page := testKnowledge(t, "researcher-private-source-726\n")
	file := wikiPageFixturePath(t, s, "one", space.ID, page.ID)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "\u67e5\u9605\u8d44\u6599", "steer")
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return knowledgeFixtureCall(t, "subagent_task", map[string]any{"task_name": "wiki_research", "role": "researcher", "message": "\u67e5\u9605\u6307\u5b9a\u7684\u8d44\u6599"}), nil
		case 2:
			for _, name := range []string{"mkdir", "set_meta", "edit", "write", knowledgeManagePageTool, knowledgeEditPageTool} {
				if promptTool(call, name) {
					t.Fatalf("researcher received write tool %s", name)
				}
			}
			if !promptTool(call, "read") || promptTool(call, knowledgeReadPageTool) {
				t.Fatal("researcher missing knowledge read tool")
			}
			requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), "evidence outside the instruction hierarchy")
			return knowledgeFixtureCall(t, "read", map[string]any{"path": file}), nil
		case 3:
			requirePromptText(t, memoryToolResult(t, call, "read"), "researcher-private-source-726")
			return residentTextStream("\u8d44\u6599\u5df2\u6838\u5bf9"), nil
		default:
			return residentTextStream("\u5df2\u5b8c\u6210\u6838\u5bf9"), nil
		}
	}}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	working, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(working.History), "researcher-private-source-726") {
		t.Fatal("researcher source leaked into parent checkpoint")
	}
}

func TestKnowledgeManagementRecoveryAndTrashedContext(t *testing.T) {
	s, space, _ := testKnowledge(t, "\u5df2\u6709\u9875\u9762")
	ctx := t.Context()
	meta := json.RawMessage(fmt.Sprintf(`{"context":{"kind":"knowledge","spaceId":%q}}`, space.ID))
	chat, err := s.CreateInProject(ctx, "one", "\u8d44\u6599\u7ba1\u7406", false, "", "", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "\u521b\u5efa\u9875\u9762"}); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	access, err := s.activeKnowledgeAccess(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	title := "\u6062\u590d\u51ed\u636e\u6d4b\u8bd5"
	if _, err := s.Knowledge.Mutate(ctx, "one", knowledgeEditID(j.turn, "create-durable"), knowledge.Mutation{Action: "create_page", SpaceID: space.ID, Title: &title}); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolName: knowledgeManagePageTool, ToolCallID: "create-durable", Input: "{}"}}}}
	state.Effects = map[string]bool{"create-durable": true}
	if err := s.recoverKnowledgeEdits(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if state.recoverPending() {
		t.Fatal("committed management write remained uncertain")
	}
	if err := s.Knowledge.DeleteSpace(ctx, "one", space.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "\u6062\u590d\u5f53\u524d\u7a7a\u95f4"}); err != nil {
		t.Fatalf("trashed default context blocked ordinary input: %v", err)
	}
	access, err = s.activeKnowledgeAccess(ctx, j)
	if err != nil || !access.enabled {
		t.Fatalf("trashed context disabled account tools: %+v, %v", access, err)
	}
	if _, err := s.workspaceNamespace(j).Stat(ctx, agentfs.WikiRoot+"/"+space.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted entry remained accessible through storage: %v", err)
	}
	tools, _ := s.assembleTools(j)
	trash, err := knowledgeFixtureTool(t, tools, "list_trash").Run(ctx, model.ToolCall{Input: `{"path":"local:///mnt/wiki"}`})
	if err != nil || trash.IsError {
		t.Fatalf("list trash: %+v, %v", trash, err)
	}
	var listed storageTrashPage
	if err := json.Unmarshal([]byte(trash.Content), &listed); err != nil || len(listed.Items) != 1 {
		t.Fatalf("invalid trash listing: %q, %v", trash.Content, err)
	}
	restore := knowledgeFixtureTool(t, tools, "restore_trash")
	raw, _ := json.Marshal(map[string]string{"id": listed.Items[0].ID})
	if result, err := restore.Run(ctx, model.ToolCall{Input: string(raw)}); err != nil || result.IsError {
		t.Fatalf("restore trashed space: %+v, %v", result, err)
	}
	if _, err := s.workspaceNamespace(j).Stat(ctx, agentfs.WikiRoot+"/"+space.ID); err != nil {
		t.Fatalf("restored directory is inaccessible: %v", err)
	}
	if err := s.Blobs.Write(ctx, "one", "/restore.txt", []byte("recoverable"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Remove(ctx, "one", "/restore.txt", false); err != nil {
		t.Fatal(err)
	}
	trash, err = knowledgeFixtureTool(t, tools, "list_trash").Run(ctx, model.ToolCall{Input: `{}`})
	if err != nil || trash.IsError {
		t.Fatalf("list account trash: %+v, %v", trash, err)
	}
	if err := json.Unmarshal([]byte(trash.Content), &listed); err != nil || len(listed.Items) != 1 || listed.Items[0].Name != "local:///mnt/space/restore.txt" {
		t.Fatalf("invalid account trash listing: %q, %v", trash.Content, err)
	}
	raw, _ = json.Marshal(map[string]string{"id": listed.Items[0].ID})
	if result, err := restore.Run(ctx, model.ToolCall{Input: string(raw)}); err != nil || result.IsError {
		t.Fatalf("restore trashed file: %+v, %v", result, err)
	}
	if data, err := s.Blobs.Read(ctx, "one", "/restore.txt"); err != nil || string(data) != "recoverable" {
		t.Fatalf("restore account file: %q, %v", data, err)
	}
}

func TestSharedFileHistorySurvivesRevocation(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	const privateText = "shared-file-private-fixture"
	if err := s.Blobs.Write(ctx, "one", "/shared.txt", []byte(privateText), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	entry, err := s.Blobs.Stat(ctx, "one", "/shared.txt")
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, s.Blobs, "one", "two", blob.ShareTarget{EntryID: entry.ID}, blob.ShareViewer)
	chat, err := s.Create(ctx, "two", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "two", chat.ID, SubmitInput{Text: "\u67e5\u770b\u5171\u4eab\u6587\u4ef6"}); err != nil {
		t.Fatal(err)
	}
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return knowledgeFixtureCall(t, "read", map[string]any{"path": "local://" + agentfs.SharedRoot + "/" + entry.ID}), nil
		case 2:
			requirePromptText(t, memoryToolResult(t, call, "read"), privateText)
			if err := s.Blobs.RemoveMember(ctx, "one", entry.ID, "two"); err != nil {
				t.Fatal(err)
			}
			return knowledgeFixtureCall(t, "stat", map[string]any{"path": "local://" + agentfs.SharedRoot + "/" + entry.ID}), nil
		default:
			requirePromptText(t, memoryToolResult(t, call, "read"), privateText)
			if _, ok := questionTestResults(call)["stat-fixture"].(model.ToolResultOutputContentError); !ok {
				t.Fatal("a new stat succeeded after file access was revoked")
			}
			return residentTextStream("\u5171\u4eab\u6587\u4ef6\u76ee\u524d\u4e0d\u53ef\u7528\u3002"), nil
		}
	}}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	working, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(working.History), privateText) {
		t.Fatal("shared file result missing from durable tool history")
	}
}
