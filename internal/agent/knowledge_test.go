package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"clara-cloud/ent/event"
	"clara-cloud/ent/messagefeedbacksnapshotitem"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/knowledge"
	"clara-cloud/internal/testutil/postgresfixture"
	"clara-code/pkg/model"
)

func testKnowledge(t *testing.T, body string) (*Service, knowledge.Space, knowledge.Page) {
	t.Helper()
	s := testService(t)
	space, page := createTestKnowledge(t, s, body)
	return s, space, page
}

func createTestKnowledge(t *testing.T, s *Service, body string) (knowledge.Space, knowledge.Page) {
	t.Helper()
	s.Knowledge = knowledge.New(s.DB, s.Blobs)
	space, err := s.Knowledge.CreateSpace(t.Context(), "one", "团队手册", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Knowledge.CreatePage(t.Context(), "one", space.ID, knowledge.CreatePageInput{Title: "Atlas 发布流程", Markdown: body})
	if err != nil {
		t.Fatal(err)
	}
	return space, page
}

func knowledgeFixtureCall(t *testing.T, name string, input map[string]any, prefix ...model.StreamPart) model.StreamResponse {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return residentPartsStream(append(prefix,
		model.StreamPart{Type: model.StreamPartTypeToolCall, ID: name + "-fixture", ToolCallName: name, ToolCallInput: string(raw)},
		model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
	)...)
}

func wikiPageFixturePath(t *testing.T, s *Service, actor, space, pageID string) string {
	t.Helper()
	location, err := s.Knowledge.StoragePath(t.Context(), actor, space, pageID)
	if err != nil {
		t.Fatal(err)
	}
	if path.Base(location) != "page.md" {
		location = path.Join(location, "page.md")
	}
	return (agentfs.Target{Scheme: "local", Path: path.Join(agentfs.WikiRoot, location)}).String()
}

func TestKnowledgePageChatEditAndSourceIsolation(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseKnowledgePageChatEdit(t, testService(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := postgresfixture.DSN(t)
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		database, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
		if err != nil {
			t.Fatal(err)
		}
		exerciseKnowledgePageChatEdit(t, testServiceWithDatabase(t, database, cfg))
	})
}

func exerciseKnowledgePageChatEdit(t *testing.T, s *Service) {
	t.Helper()
	const rawSource = "Atlas-shared-annotation-42"
	const newText = "Atlas-revised-annotation-76"
	const rawReasoning = "private-reasoning-copy-of-wiki-annotation"
	space, page := createTestKnowledge(t, s, "此页含有 "+rawSource+"。\n")
	file := wikiPageFixturePath(t, s, "one", space.ID, page.ID)
	ctx := t.Context()
	chat, err := s.GetOrCreatePageConversation(ctx, "one", space.ID, page.ID)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := s.GetOrCreatePageConversation(ctx, "one", space.ID, page.ID)
	if err != nil || opened.ID != chat.ID {
		t.Fatalf("page conversation was not reused: %+v, %v", opened, err)
	}
	if _, err := s.GetOrCreatePageConversation(ctx, "two", space.ID, page.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("foreign account opened a page chat: %v", err)
	}
	ordinary := ordinaryTest(t, s)
	if _, err := s.Submit(ctx, "one", ordinary.ID, SubmitInput{Text: "改一改", KnowledgeEdit: true}); err != nil {
		t.Fatalf("ordinary chat rejected account-level knowledge access: %v", err)
	}
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if !promptTool(call, "read") || !promptTool(call, "edit") || promptTool(call, knowledgeReadPageTool) || promptTool(call, knowledgeEditPageTool) {
			t.Fatalf("missing tools on authorized edit step %d: %+v", step, call.Tools)
		}
		switch step {
		case 1:
			return knowledgeFixtureCall(t, "read", map[string]any{"path": file, "anchored": true}), nil
		case 2:
			read := memoryToolResult(t, call, "read")
			requirePromptText(t, read, rawSource)
			requirePromptText(t, promptLayerText(call, model.MessageRoleUser), knowledgePageURL(space.ID, page.ID))
			header, rest, _ := strings.Cut(read, "\n")
			var line string
			for row := range strings.SplitSeq(rest, "\n") {
				if strings.Contains(row, rawSource) {
					line, _, _ = strings.Cut(row, ":")
					break
				}
			}
			if line == "" {
				t.Fatalf("no anchor in %q", read)
			}
			return knowledgeFixtureCall(t, "edit", map[string]any{"input": header + "\nPUT " + line + ".=" + line + ":\n+此页含有 " + newText + "。"},
				model.StreamPart{Type: model.StreamPartTypeReasoningStart, ID: "thought"},
				model.StreamPart{Type: model.StreamPartTypeReasoningDelta, ID: "thought", Delta: rawReasoning},
				model.StreamPart{Type: model.StreamPartTypeReasoningEnd, ID: "thought"}), nil
		default:
			if result := memoryToolResult(t, call, "edit"); strings.Contains(result, "资料片段不可用") {
				t.Fatal(result)
			}
			for _, message := range call.Prompt {
				for _, part := range message.Content {
					if _, ok := model.AsMessagePart[model.ReasoningPart](part); ok {
						t.Fatal("knowledge reasoning was replayed into a later request")
					}
				}
			}
			return residentTextStream("已更新相关注释。"), nil
		}
	}}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "修改此页的注释", KnowledgeEdit: true}); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, chat.ID)
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	updated, err := s.Knowledge.GetPage(ctx, "one", space.ID, page.ID)
	if err != nil || updated.Revision != page.Revision+1 || !strings.Contains(updated.Markdown, newText) || strings.Contains(updated.Markdown, rawSource) {
		t.Fatalf("edit was not saved: %+v, %v", updated, err)
	}
	finished, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil {
		t.Fatal(err)
	}
	working, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	activities, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID)).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	persisted := string(finished.Checkpoint) + string(working.History) + string(working.PromptWindow)
	for _, activity := range activities {
		persisted += activity.Body
	}
	if strings.Contains(persisted, rawSource) || strings.Contains(persisted, newText) || strings.Contains(persisted, rawReasoning) {
		t.Fatal("knowledge content or edit arguments leaked into the chat checkpoint, context, or timeline")
	}
	feedbackID, err := s.SetMessageFeedback(ctx, "one", chat.ID, j.turn+":answer", feedbackPositive)
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.DB.MessageFeedbackSnapshotItem.Query().Where(messagefeedbacksnapshotitem.FeedbackIDEQ(feedbackID)).All(ctx)
	if err != nil || len(items) < 2 {
		t.Fatalf("missing feedback snapshot items: %v", err)
	}
	for _, item := range items {
		body := string(item.Body)
		if strings.Contains(body, rawSource) || strings.Contains(body, newText) || strings.Contains(body, rawReasoning) {
			t.Fatal("raw knowledge content leaked into feedback")
		}
	}
	if _, err := s.Regenerate(ctx, "one", chat.ID, j.turn, "", nil); err != nil {
		t.Fatal(err)
	}
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, _ int) (model.StreamResponse, error) {
		if !promptTool(call, "edit") || !promptTool(call, "read") {
			t.Fatal("reply regeneration lost account-level knowledge tools")
		}
		return residentTextStream("已查看页面。"), nil
	}}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeReferencesPreferSourcesAndRespectRevocation(t *testing.T) {
	s, space, page := testKnowledge(t, "Atlas 独有投产时间 21:00\n")
	ctx := t.Context()
	other, err := s.Knowledge.CreatePage(ctx, "one", space.ID, knowledge.CreatePageInput{Title: "Atlas 财务", Markdown: "另一个页面"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Knowledge.InviteMember(ctx, "one", space.ID, "two@test.local", knowledge.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if err := s.Knowledge.RespondInvitation(ctx, "two", space.ID, true); err != nil {
		t.Fatal(err)
	}
	file := wikiPageFixturePath(t, s, "two", space.ID, page.ID)
	chat, err := s.Create(ctx, "two", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "two", chat.ID, SubmitInput{Text: "项目资料", KnowledgeReferences: []KnowledgeReference{{SpaceID: "forged"}}}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("forged reference accepted: %v", err)
	}
	if _, err := s.Submit(ctx, "two", chat.ID, SubmitInput{Text: "项目资料", KnowledgeReferences: []KnowledgeReference{{SpaceID: space.ID, PageID: page.ID}}}); err != nil {
		t.Fatal(err)
	}
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if !promptTool(call, "edit") {
			t.Fatal("viewer cannot manage its own spaces")
		}
		switch step {
		case 1:
			return knowledgeFixtureCall(t, "search", map[string]any{"query": "Atlas", "path": "local:///mnt/wiki"}), nil
		case 2:
			result := memoryToolResult(t, call, "search")
			requirePromptText(t, result, page.ID)
			if !strings.Contains(result, other.ID) {
				t.Fatal("selected references incorrectly restricted account-wide search")
			}
			if err := s.Knowledge.RemoveMember(ctx, "one", space.ID, "two"); err != nil {
				t.Fatal(err)
			}
			return knowledgeFixtureCall(t, "read", map[string]any{"path": file}), nil
		default:
			if !promptTool(call, "read") || !promptTool(call, "search") {
				t.Fatal("membership revocation removed account-level capabilities")
			}
			requirePromptText(t, memoryToolResult(t, call, "search"), "资料片段不可用")
			return residentTextStream("此资料目前不可用。"), nil
		}
	}}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	titleJob, err := s.nextConversationTitleJob(ctx)
	if err != nil || titleJob.ConversationID != chat.ID || !titleJob.Private {
		t.Fatalf("title generation can archive a knowledge-backed answer: %+v, %v", titleJob, err)
	}
}

func TestKnowledgeEditReceiptRecoversWithoutToolArguments(t *testing.T) {
	s, space, page := testKnowledge(t, "首段\n")
	ctx := t.Context()
	chat, err := s.GetOrCreatePageConversation(ctx, "one", space.ID, page.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "更新首段", KnowledgeEdit: true}); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("cannot start test run: %v", err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	const callID = "pending-knowledge-edit"
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolName: knowledgeEditPageTool, ToolCallID: callID, Input: `{"markdown":"opaque-edit-fixture"}`},
	}}}
	state.Effects = map[string]bool{callID: true}
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Knowledge.SavePage(ctx, "one", space.ID, page.ID, knowledge.SavePageInput{
		BaseRevision: page.Revision, OperationID: knowledgeEditID(j.turn, callID), ClientID: j.turn, Markdown: "已保存\n",
	}); err != nil {
		t.Fatal(err)
	}
	recovered, err := s.begin(ctx, j)
	if err != nil || recovered == nil {
		t.Fatalf("cannot resume test run: %v", err)
	}
	part, _ := model.AsMessagePart[model.ToolCallPart](recovered.Staged[0].Content[0])
	if part.Input != "{}" {
		t.Fatalf("raw arguments survived checkpoint: %q", part.Input)
	}
	if err := s.recoverKnowledgeEdits(ctx, j, recovered); err != nil {
		t.Fatal(err)
	}
	result, _ := model.AsMessagePart[model.ToolResultPart](recovered.Results[callID].Content[0])
	text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output)
	if !ok || !strings.Contains(text.Text, `"revision":1`) || recovered.recoverPending() {
		t.Fatalf("edit receipt was not recognized: %+v", result)
	}
}

func TestKnowledgeProjectDefaultsAndQueuedReferences(t *testing.T) {
	s, space, page := testKnowledge(t, "项目的发布历史\n")
	ctx := t.Context()
	project, err := s.DB.SidebarGroup.Create().SetID("wiki-project").SetAccountID("one").SetTitle("Atlas 项目").SetPosition(1).
		SetKnowledgeReferences(encodeKnowledgeReferences([]KnowledgeReference{{SpaceID: space.ID}})).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateInProject(ctx, "one", "项目聊天", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "使用项目资料"}); err != nil {
		t.Fatal(err)
	}
	refs := []KnowledgeReference{{SpaceID: space.ID, PageID: page.ID}}
	item, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "改问另一项", Mode: "queue", KnowledgeReferences: refs})
	if err != nil {
		t.Fatal(err)
	}
	queued := queueTest(t, s, chat.ID)
	if len(queued.Messages) != 1 || !slices.Equal(queued.Messages[0].KnowledgeReferences, refs) {
		t.Fatalf("queued references lost: %+v", queued.Messages)
	}
	result, err := s.ChangeQueue(ctx, "one", chat.ID, item.MessageID, "withdraw", queued.Version)
	if err != nil || result.Withdrawn == nil || !slices.Equal(result.Withdrawn.KnowledgeReferences, refs) {
		t.Fatalf("withdrawn references lost: %+v, %v", result.Withdrawn, err)
	}
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("cannot start project run: %v", err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	access, err := s.activeKnowledgeAccess(ctx, j)
	if err != nil || !slices.Equal(access.sources, []knowledge.Reference{{SpaceID: space.ID}}) || !access.writable {
		t.Fatalf("project defaults not applied as read-only: %+v, %v", access, err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "本轮仅用这一页", KnowledgeReferences: refs, WithdrawnMessageID: item.MessageID}); err != nil {
		t.Fatal(err)
	}
	if before, err := s.activeKnowledgeAccess(ctx, j); err != nil || !slices.Equal(before.sources, access.sources) {
		t.Fatalf("undelivered steering changed the active scopes: %+v, %v", before, err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	access, err = s.activeKnowledgeAccess(ctx, j)
	if err != nil || !slices.Equal(access.sources, []knowledge.Reference{{SpaceID: space.ID, PageID: page.ID}}) {
		t.Fatalf("explicit page reference did not override project defaults: %+v, %v", access, err)
	}
	if err := s.DB.SidebarGroup.UpdateOneID(project.ID).SetWorkspaceAccess(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	access, err = s.activeKnowledgeAccess(ctx, j)
	if err != nil || !access.enabled || !access.writable || len(access.sources) == 0 {
		t.Fatalf("isolated project lost account-level knowledge access: %+v, %v", access, err)
	}
}
