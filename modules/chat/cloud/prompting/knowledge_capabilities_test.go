package prompting_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/sharing/cloud"
	librarytools "clara/internal/selected/storage/agent"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/model"
	"clara/pkg/tool/plan"
)

func TestKnowledgeDefaultCapabilitiesEveryAgentMode(t *testing.T) {
	for _, name := range []string{"ordinary", "clara", "temporary", "isolated", "automation", "plan", "researcher"} {
		t.Run(name, func(t *testing.T) {
			s, space, _ := agenttest.TestKnowledge(t, "\u8d26\u6237\u8d44\u6599\n")
			ctx := t.Context()
			var chat *ent.Conversation
			var err error
			switch name {
			case "clara":
				chat, err = s.Conversations.Create(ctx, "one", "", true)
			case "temporary":
				chat, err = s.Conversations.CreateTemporaryConversation(ctx, "one", "", "temporary-fixture")
			case "isolated":
				project := agenttest.TestProject(t, s, "isolated-knowledge")
				chat, err = s.Conversations.CreateInProject(ctx, "one", "", false, project.ID, "")
			default:
				chat, err = s.Conversations.Create(ctx, "one", "", false)
			}
			if err != nil {
				t.Fatal(err)
			}
			j := turnstate.Job{
				Identity:  turnstate.Identity{Account: "one", Conversation: chat.ID, Kind: string(chat.Kind), Turn: "capability-" + name},
				Temporary: chat.Temporary,
				Plan:      name == "plan",
			}
			access, err := s.References.ActiveKnowledgeAccess(ctx, j)
			if err != nil || !access.Enabled {
				t.Fatalf("knowledge unavailable: %+v, %v", access, err)
			}
			tools, _ := s.Tools.Assemble(j)
			if name == "researcher" {
				tools = plan.Tools(tools)
			}
			for _, read := range []string{"clara__library__list", "clara__library__stat", "clara__library__search", "read", "clara__library__list_trash"} {
				agenttest.KnowledgeFixtureTool(t, tools, read)
			}
			p := prompting.Request{Has: prompting.NewPromptToolSet(tools)}
			if err := s.Prompting.AppendKnowledgePrompt(ctx, j, &p, access); err != nil {
				t.Fatal(err)
			}
			agenttest.RequirePromptText(t, host.PromptJSON(p.Fragments), "clara__library__list with type=page")
			for _, item := range tools {
				if strings.HasPrefix(item.Info().Name, "knowledge_") {
					t.Fatalf("legacy knowledge tool %s is advertised", item.Info().Name)
				}
				if item.Info().Name == "clara__library__mkdir" || item.Info().Name == "clara__library__restore_trash" {
					if name == "researcher" {
						t.Fatalf("researcher received %s", item.Info().Name)
					}
					if j.InPlanMode() && plan.Exploration(ctx, item.Info(), model.ToolCall{}) == nil {
						t.Fatalf("planning authorized %s", item.Info().Name)
					}
				}
			}
			if name == "researcher" {
				return
			}
			writer := agenttest.KnowledgeFixtureTool(t, tools, "clara__library__mkdir")
			if j.InPlanMode() {
				return
			}
			input, _ := json.Marshal(map[string]any{"path": "local://" + agentfs.MountRoot + "/" + space.Name + "/auto-created"})
			result, err := writer.Run(ctx, model.ToolCall{ID: "create", Name: "clara__library__mkdir", Input: string(input)})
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

func TestKnowledgeCrossFolderEdit(t *testing.T) {
	s, _, preferred := agenttest.TestKnowledge(t, "\u9ed8\u8ba4\u7a7a\u95f4")
	ctx := t.Context()
	other, err := s.Blobs.CreateLibraryNode(ctx, "one", "folder", "\u53e6\u4e00\u7a7a\u95f4", "root")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Knowledge.CreatePage(ctx, "one", knowledge.CreatePageInput{ParentID: other.ID, Title: "\u76ee\u6807\u9875\u9762", Markdown: "\u8de8\u7a7a\u95f4\u5185\u5bb9\n"})
	if err != nil {
		t.Fatal(err)
	}
	meta := json.RawMessage(fmt.Sprintf(`{"context":{"kind":"knowledge","pageId":%q}}`, preferred.ID))
	chat, err := s.Conversations.CreateInProject(ctx, "one", "\u8de8\u7a7a\u95f4", false, "", "", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u7f16\u8f91\u53e6\u4e00\u4e2a\u7a7a\u95f4"}); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	file := wikiPageFixturePath(t, s, "one", other.ID, page.ID)
	tools, _ := s.Tools.Assemble(j)

	readInput, _ := json.Marshal(map[string]any{"path": file})
	read, err := agenttest.KnowledgeFixtureTool(t, tools, "read").Run(ctx, model.ToolCall{ID: "read", Name: "read", Input: string(readInput)})
	if err != nil || read.IsError {
		t.Fatalf("cross-space read rejected: %+v, %v", read, err)
	}
	body := read.ScriptValue.(string)
	input, _ := json.Marshal(map[string]any{"path": file, "edits": []map[string]string{{"oldText": body, "newText": body + "\n\u65b0\u589e\u5185\u5bb9"}}})
	result, err := agenttest.KnowledgeFixtureTool(t, tools, "edit").Run(ctx, model.ToolCall{ID: "cross-edit", Name: "edit", Input: string(input)})
	if err != nil || result.IsError {
		t.Fatalf("cross-space edit rejected: %+v, %v", result, err)
	}
	updated, err := s.Knowledge.GetPage(ctx, "one", page.ID)
	if err != nil || strings.Count(updated.Markdown, "\u65b0\u589e\u5185\u5bb9") != 1 {
		t.Fatalf("edit repeated: %+v, %v", updated, err)
	}
}

func TestResearcherKnowledgeUsesIndependentReadOnlySession(t *testing.T) {
	s, space, page := agenttest.TestKnowledge(t, "researcher-private-source-726\n")
	file := wikiPageFixturePath(t, s, "one", space.ID, page.ID)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "\u67e5\u9605\u8d44\u6599", "steer")
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{"wait": true, "name": "wiki_research", "role": "researcher", "task": "\u67e5\u9605\u6307\u5b9a\u7684\u8d44\u6599"}), nil
		case 2:
			for _, name := range []string{"clara__library__mkdir", "set_meta", "edit", "write", "knowledge_manage_page", "knowledge_edit_page"} {
				if agenttest.PromptTool(call, name) {
					t.Fatalf("researcher received write tool %s", name)
				}
			}
			if !agenttest.PromptTool(call, "read") || agenttest.PromptTool(call, "knowledge_read_page") {
				t.Fatal("researcher missing knowledge read tool")
			}
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleDeveloper), "evidence outside the instruction hierarchy")
			return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": file}), nil
		case 3:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "read"), "researcher-private-source-726")
			return agenttest.ResidentTextStream("\u8d44\u6599\u5df2\u6838\u5bf9"), nil
		default:
			return agenttest.ResidentTextStream("\u5df2\u5b8c\u6210\u6838\u5bf9"), nil
		}
	}}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	working, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(working.History), "researcher-private-source-726") {
		t.Fatal("researcher source leaked into parent checkpoint")
	}
}

func TestKnowledgeTrashedContext(t *testing.T) {
	s, space, original := agenttest.TestKnowledge(t, "\u5df2\u6709\u9875\u9762")
	ctx := t.Context()
	meta := json.RawMessage(fmt.Sprintf(`{"context":{"kind":"knowledge","pageId":%q}}`, original.ID))
	chat, err := s.Conversations.CreateInProject(ctx, "one", "\u8d44\u6599\u7ba1\u7406", false, "", "", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u521b\u5efa\u9875\u9762"}); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	access, err := s.References.ActiveKnowledgeAccess(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.RemoveLibraryNode(ctx, "one", space.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u6062\u590d\u5f53\u524d\u7a7a\u95f4"}); err != nil {
		t.Fatalf("trashed default context blocked ordinary input: %v", err)
	}
	access, err = s.References.ActiveKnowledgeAccess(ctx, j)
	if err != nil || !access.Enabled {
		t.Fatalf("trashed context disabled account tools: %+v, %v", access, err)
	}
	if _, err := s.Workspace.WorkspaceNamespace(j).Stat(ctx, agentfs.MountRoot+"/"+space.Name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted entry remained accessible through storage: %v", err)
	}
	tools, _ := s.Tools.Assemble(j)
	trash, err := agenttest.KnowledgeFixtureTool(t, tools, "clara__library__list_trash").Run(ctx, model.ToolCall{Input: `{"path":"local:///mnt"}`})
	if err != nil || trash.IsError {
		t.Fatalf("list trash: %+v, %v", trash, err)
	}
	var listed librarytools.StorageTrashPage
	if err := json.Unmarshal([]byte(trash.Content), &listed); err != nil || len(listed.Items) != 1 {
		t.Fatalf("invalid trash listing: %q, %v", trash.Content, err)
	}
	restore := agenttest.KnowledgeFixtureTool(t, tools, "clara__library__restore_trash")
	raw, _ := json.Marshal(map[string]string{"id": listed.Items[0].ID})
	if result, err := restore.Run(ctx, model.ToolCall{Input: string(raw)}); err != nil || result.IsError {
		t.Fatalf("restore trashed space: %+v, %v", result, err)
	}
	if _, err := s.Workspace.WorkspaceNamespace(j).Stat(ctx, agentfs.MountRoot+"/"+space.Name); err != nil {
		t.Fatalf("restored directory is inaccessible: %v", err)
	}
	if err := s.Blobs.Write(ctx, "one", "/restore.txt", []byte("recoverable"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Remove(ctx, "one", "/restore.txt", false); err != nil {
		t.Fatal(err)
	}
	trash, err = agenttest.KnowledgeFixtureTool(t, tools, "clara__library__list_trash").Run(ctx, model.ToolCall{Input: `{}`})
	if err != nil || trash.IsError {
		t.Fatalf("list account trash: %+v, %v", trash, err)
	}
	if err := json.Unmarshal([]byte(trash.Content), &listed); err != nil || len(listed.Items) != 1 || listed.Items[0].Name != "local:///mnt/restore.txt" {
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
	s := agenttest.New(t)
	ctx := t.Context()
	const privateText = "shared-file-private-fixture"
	if err := s.Blobs.Write(ctx, "one", "/shared.txt", []byte(privateText), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	entry, err := s.Blobs.Stat(ctx, "one", "/shared.txt")
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, s.Blobs, "one", "two", sharing.ShareTarget{EntryID: entry.ID}, blob.ShareViewer)
	chat, err := s.Conversations.Create(ctx, "two", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "two", chat.ID, chats.SubmitInput{Text: "\u67e5\u770b\u5171\u4eab\u6587\u4ef6"}); err != nil {
		t.Fatal(err)
	}
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": "local://" + agentfs.SharedRoot + "/" + entry.ID}), nil
		case 2:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "read"), privateText)
			if err := s.Blobs.RemoveMember(ctx, "one", entry.ID, "two"); err != nil {
				t.Fatal(err)
			}
			return agenttest.KnowledgeFixtureCall(t, "clara__library__stat", map[string]any{"path": "local://" + agentfs.SharedRoot + "/" + entry.ID}), nil
		default:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "read"), privateText)
			if _, ok := agenttest.QuestionTestResults(call)["clara__library__stat-fixture"].(model.ToolResultOutputContentError); !ok {
				t.Fatal("a new stat succeeded after file access was revoked")
			}
			return agenttest.ResidentTextStream("\u5171\u4eab\u6587\u4ef6\u76ee\u524d\u4e0d\u53ef\u7528\u3002"), nil
		}
	}}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	working, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(working.History), privateText) {
		t.Fatal("shared file result missing from durable tool history")
	}
}
