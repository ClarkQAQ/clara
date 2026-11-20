package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/knowledge"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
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
			s, space, _ := testKnowledge(t, "账户资料\n")
			ctx := t.Context()
			var chat *ent.Conversation
			var err error
			switch name {
			case "clara":
				chat, err = s.Create(ctx, "one", "", true)
			case "temporary":
				chat, err = s.CreateTemporaryConversation(ctx, "one", "", "temporary-fixture")
			case "isolated":
				project, e := s.DB.SidebarGroup.Create().SetID("isolated-knowledge").SetAccountID("one").SetTitle("隔离文件").SetPosition(1).SetWorkspaceAccess(false).Save(ctx)
				if e != nil {
					t.Fatal(e)
				}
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
			writable := name != "plan" && name != "researcher"
			foundWrite := false
			for _, item := range tools {
				if isKnowledgeTool(item.Info().Name) {
					t.Fatalf("legacy knowledge tool %s is advertised", item.Info().Name)
				}
				foundWrite = foundWrite || item.Info().Name == "mkdir" || item.Info().Name == "restore_trash"
			}
			if foundWrite != writable {
				t.Fatalf("write capability: got %v want %v", foundWrite, writable)
			}
			if !writable {
				return
			}
			writer := knowledgeFixtureTool(t, tools, "mkdir")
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

func TestKnowledgeCrossSpaceEditAndRecovery(t *testing.T) {
	s, preferred, _ := testKnowledge(t, "默认空间")
	ctx := t.Context()
	other, err := s.Knowledge.CreateSpace(ctx, "one", "另一空间", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Knowledge.CreatePage(ctx, "one", other.ID, knowledge.CreatePageInput{Title: "目标页面", Markdown: "跨空间内容\n"})
	if err != nil {
		t.Fatal(err)
	}
	meta := json.RawMessage(fmt.Sprintf(`{"context":{"kind":"knowledge","spaceId":%q}}`, preferred.ID))
	chat, err := s.CreateInProject(ctx, "one", "跨空间", false, "", "", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "编辑另一个空间"}); err != nil {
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
	k := newKnowledgeSession(s, j)
	file := wikiPageFixturePath(t, s, "one", other.ID, page.ID)
	tools, _ := s.assembleTools(j)
	tools = k.protectWorkspace(tools)
	readInput, _ := json.Marshal(map[string]any{"path": file, "anchored": true})
	read, err := knowledgeFixtureTool(t, tools, "read").Run(ctx, model.ToolCall{ID: "read", Name: "read", Input: string(readInput)})
	if err != nil || read.IsError {
		t.Fatalf("cross-space read rejected: %+v, %v", read, err)
	}
	expanded := k.expand(ctx, []model.Message{{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{
		ToolCallID: "read", Output: model.ToolResultOutputContentText{Text: read.Content}, ClientMetadata: read.Metadata,
	}}}}, Demo{}, requestPrompt{})
	part, _ := model.AsMessagePart[model.ToolResultPart](expanded[0].Content[0])
	readOutput, _ := model.AsToolResultOutputType[model.ToolResultOutputContentText](part.Output)
	header, _, _ := strings.Cut(readOutput.Text, "\n")
	input, _ := json.Marshal(map[string]any{"input": header + "\nPUT >$:\n+新增内容"})
	result, err := knowledgeFixtureTool(t, tools, "edit").Run(ctx, model.ToolCall{ID: "cross-edit", Name: "edit", Input: string(input)})
	if err != nil || result.IsError {
		t.Fatalf("cross-space edit rejected: %+v, %v", result, err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "cross-edit", ToolName: "edit", Input: "{}"}}}}
	state.Effects = map[string]bool{"cross-edit": true}
	state.PrivateToolCalls = map[string]bool{"cross-edit": true}
	if err := s.recoverKnowledgeEdits(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if len(state.Results["cross-edit"].Content) == 0 || state.recoverPending() {
		t.Fatal("cross-space operation was not recovered")
	}
	updated, err := s.Knowledge.GetPage(ctx, "one", other.ID, page.ID)
	if err != nil || strings.Count(updated.Markdown, "新增内容") != 1 {
		t.Fatalf("edit repeated: %+v, %v", updated, err)
	}
}

func TestResearcherKnowledgeUsesIndependentReadOnlySession(t *testing.T) {
	s, space, page := testKnowledge(t, "researcher-private-source-726\n")
	file := wikiPageFixturePath(t, s, "one", space.ID, page.ID)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "查阅资料", "steer")
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return knowledgeFixtureCall(t, "subagent_task", map[string]any{"task_name": "wiki_research", "role": "researcher", "message": "查阅指定的资料"}), nil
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
			return residentTextStream("资料已核对"), nil
		default:
			return residentTextStream("已完成核对"), nil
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
	s, space, _ := testKnowledge(t, "已有页面")
	ctx := t.Context()
	meta := json.RawMessage(fmt.Sprintf(`{"context":{"kind":"knowledge","spaceId":%q}}`, space.ID))
	chat, err := s.CreateInProject(ctx, "one", "资料管理", false, "", "", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "创建页面"}); err != nil {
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
	title := "恢复凭据测试"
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
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "恢复当前空间"}); err != nil {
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

func TestSharedFileToolResultsFollowCurrentAccess(t *testing.T) {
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
	if _, err := s.Blobs.InviteMember(ctx, "one", entry.ID, "two@test.local", blob.ShareViewer); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.RespondToInvite(ctx, "two", entry.ID, true); err != nil {
		t.Fatal(err)
	}
	chat, err := s.Create(ctx, "two", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "two", chat.ID, SubmitInput{Text: "查看共享文件"}); err != nil {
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
			return knowledgeFixtureCall(t, "stat", map[string]any{"path": "local:///mnt/space"}), nil
		default:
			requirePromptText(t, memoryToolResult(t, call, "read"), "资料片段不可用")
			return residentTextStream("共享文件目前不可用。"), nil
		}
	}}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	working, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(working.History), privateText) {
		t.Fatal("shared file content remained in durable tool history")
	}
}
