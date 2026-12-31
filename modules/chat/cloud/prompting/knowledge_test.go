package prompting_test

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"clara/ent/cloud/event"
	"clara/ent/cloud/messagefeedbacksnapshotitem"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	references "clara/internal/selected/knowledge/agent"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/model"
)

func wikiPageFixturePath(t *testing.T, s *agent.Service, actor, space, pageID string) string {
	t.Helper()
	node, err := s.Blobs.LibraryEntry(t.Context(), actor, pageID)
	if err != nil {
		t.Fatal(err)
	}
	location := path.Join(agentfs.MountRoot, node.Path)
	if node.ShareID != "" {
		location = path.Join(agentfs.SharedRoot, node.ShareID, node.RelativePath)
	}
	return (agentfs.Target{Scheme: "local", Path: location}).String()
}

func TestKnowledgePageChatEditAndHistory(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseKnowledgePageChatEdit(t, agenttest.New(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := postgresfixture.DSN(t)
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		database, err := store.Initialize(t.Context(), store.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
		if err != nil {
			t.Fatal(err)
		}
		exerciseKnowledgePageChatEdit(t, agenttest.TestServiceWithDatabase(t, database, cfg))
	})
}

func exerciseKnowledgePageChatEdit(t *testing.T, s *agent.Service) {
	t.Helper()
	const rawSource = "Atlas-shared-annotation-42"
	const newText = "Atlas-revised-annotation-76"
	const rawReasoning = "private-reasoning-copy-of-wiki-annotation"
	space, page := agenttest.CreateTestKnowledge(t, s, "\u6b64\u9875\u542b\u6709 "+rawSource+"\u3002\n")
	file := wikiPageFixturePath(t, s, "one", space.ID, page.ID)
	ctx := t.Context()
	chat, err := s.Conversations.CreateInProject(ctx, "one", "Page", false, "", "", agenttest.TestPageChatMeta(page.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.CreateInProject(ctx, "two", "Page", false, "", "", agenttest.TestPageChatMeta(page.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("foreign account opened a page chat: %v", err)
	}
	ordinary := agenttest.OrdinaryTest(t, s)
	if _, err := s.Conversations.Submit(ctx, "one", ordinary.ID, chats.SubmitInput{Text: "\u6539\u4e00\u6539"}); err != nil {
		t.Fatalf("ordinary chat rejected account-level knowledge access: %v", err)
	}
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if !agenttest.PromptTool(call, "read") || !agenttest.PromptTool(call, "edit") || agenttest.PromptTool(call, "knowledge_read_page") || agenttest.PromptTool(call, "knowledge_edit_page") {
			t.Fatalf("missing tools on authorized edit step %d: %+v", step, call.Tools)
		}
		switch step {
		case 1:
			return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": file}), nil
		case 2:
			read := agenttest.MemoryToolResult(t, call, "read")
			agenttest.RequirePromptText(t, read, rawSource)
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleUser), references.KnowledgePageURL(page.ID))
			return agenttest.KnowledgeFixtureCall(t, "edit", map[string]any{"path": file, "edits": []map[string]string{{"oldText": rawSource, "newText": newText}}},
				model.StreamPart{Type: model.StreamPartTypeReasoningStart, ID: "thought"},
				model.StreamPart{Type: model.StreamPartTypeReasoningDelta, ID: "thought", Delta: rawReasoning},
				model.StreamPart{Type: model.StreamPartTypeReasoningEnd, ID: "thought"}), nil
		default:
			if result := agenttest.MemoryToolResult(t, call, "edit"); strings.Contains(result, "This knowledge excerpt is unavailable.") {
				t.Fatal(result)
			}
			return agenttest.ResidentTextStream("\u5df2\u66f4\u65b0\u76f8\u5173\u6ce8\u91ca\u3002"), nil
		}
	}}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u4fee\u6539\u6b64\u9875\u7684\u6ce8\u91ca"}); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	updated, err := s.Knowledge.GetPage(ctx, "one", page.ID)
	if err != nil || updated.SessionID == page.SessionID || !strings.Contains(updated.Markdown, newText) || strings.Contains(updated.Markdown, rawSource) {
		t.Fatalf("edit was not saved: %+v, %v", updated, err)
	}
	finished, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil {
		t.Fatal(err)
	}
	working, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	activities, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID)).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, history := range []string{string(finished.Checkpoint), string(working.History)} {
		agenttest.RequirePromptText(t, history, rawSource, newText, rawReasoning)
	}
	var activityText strings.Builder
	for _, activity := range activities {
		activityText.WriteString(activity.Body)
	}
	agenttest.RequirePromptText(t, activityText.String(), rawSource, newText)
	feedbackID, err := s.Conversations.SetMessageFeedback(ctx, "one", chat.ID, chatlog.AnswerMessageKey(j.Turn), chats.FeedbackPositive)
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.DB.MessageFeedbackSnapshotItem.Query().Where(messagefeedbacksnapshotitem.FeedbackIDEQ(feedbackID)).All(ctx)
	if err != nil || len(items) < 2 {
		t.Fatalf("missing feedback snapshot items: %v", err)
	}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, j.Turn, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, _ int) (model.StreamResponse, error) {
		if !agenttest.PromptTool(call, "edit") || !agenttest.PromptTool(call, "read") {
			t.Fatal("reply regeneration lost account-level knowledge tools")
		}
		return agenttest.ResidentTextStream("\u5df2\u67e5\u770b\u9875\u9762\u3002"), nil
	}}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeReferencesPreferSourcesAndRespectRevocation(t *testing.T) {
	s, space, page := agenttest.TestKnowledge(t, "Atlas \u72ec\u6709\u6295\u4ea7\u65f6\u95f4 21:00\n")
	ctx := t.Context()
	other, err := s.Knowledge.CreatePage(ctx, "one", knowledge.CreatePageInput{ParentID: space.ID, Title: "Atlas \u8d22\u52a1", Markdown: "\u53e6\u4e00\u4e2a\u9875\u9762"})
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, s.Blobs, "one", "two", sharing.ShareTarget{EntryID: space.ID}, knowledge.RoleViewer)
	file := wikiPageFixturePath(t, s, "two", space.ID, page.ID)
	chat, err := s.Conversations.Create(ctx, "two", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "two", chat.ID, chats.SubmitInput{Text: "\u9879\u76ee\u8d44\u6599", KnowledgeReferences: []chatlog.KnowledgeReference{{PageID: "libfile_01ma9r4969enwsxkzwr8g3adhn"}}}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("forged reference accepted: %v", err)
	}
	if _, err := s.Conversations.Submit(ctx, "two", chat.ID, chats.SubmitInput{Text: "\u9879\u76ee\u8d44\u6599", KnowledgeReferences: []chatlog.KnowledgeReference{{PageID: page.ID}}}); err != nil {
		t.Fatal(err)
	}
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if !agenttest.PromptTool(call, "edit") {
			t.Fatal("viewer cannot manage its own spaces")
		}
		switch step {
		case 1:
			return agenttest.KnowledgeFixtureCall(t, "clara__library__list", map[string]any{"query": "Atlas", "path": "local:///shared", "type": "page"}), nil
		case 2:
			result := agenttest.MemoryToolResult(t, call, "clara__library__list")
			agenttest.RequirePromptText(t, result, page.ID)
			if !strings.Contains(result, other.ID) {
				t.Fatal("selected references incorrectly restricted account-wide search")
			}
			if err := s.Blobs.RemoveMember(ctx, "one", space.ID, "two"); err != nil {
				t.Fatal(err)
			}
			return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": file}), nil
		default:
			if !agenttest.PromptTool(call, "read") || !agenttest.PromptTool(call, "clara__library__list") {
				t.Fatal("membership revocation removed account-level capabilities")
			}
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "clara__library__list"), page.ID, other.ID)
			if _, ok := agenttest.QuestionTestResults(call)["read-fixture"].(model.ToolResultOutputContentError); !ok {
				t.Fatal("a new read succeeded after membership was revoked")
			}
			return agenttest.ResidentTextStream("\u6b64\u8d44\u6599\u76ee\u524d\u4e0d\u53ef\u7528\u3002"), nil
		}
	}}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	titleJob, err := s.Titles.NextConversationTitleJob(ctx)
	if err != nil || titleJob.ConversationID != chat.ID || titleJob.Private {
		t.Fatalf("unexpected title generation policy: %+v, %v", titleJob, err)
	}
}

func TestFileEditPreservesArgumentsAndRequiresVerificationAfterInterruption(t *testing.T) {
	s, _, page := agenttest.TestKnowledge(t, "\u9996\u6bb5\n")
	ctx := t.Context()
	chat, err := s.Conversations.CreateInProject(ctx, "one", "Page", false, "", "", agenttest.TestPageChatMeta(page.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u66f4\u65b0\u9996\u6bb5"}); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("cannot start test run: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	const callID = "pending-knowledge-edit"
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolName: "edit", ToolCallID: callID, Input: `{"markdown":"opaque-edit-fixture"}`},
	}}}
	state.Effects = map[string]bool{callID: true}
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	recovered, err := s.Execution.Begin(ctx, j)
	if err != nil || recovered == nil {
		t.Fatalf("cannot resume test run: %v", err)
	}
	part, _ := model.AsMessagePart[model.ToolCallPart](recovered.Staged[0].Content[0])
	if part.Input != `{"markdown":"opaque-edit-fixture"}` {
		t.Fatalf("checkpoint lost edit arguments: %q", part.Input)
	}
	if !recovered.RecoverPending() {
		t.Fatal("uncertain file mutation was treated as a success")
	}
}

func TestProjectOnlyIncludesExplicitPageReferences(t *testing.T) {
	s, _, page := agenttest.TestKnowledge(t, "\u9879\u76ee\u7684\u53d1\u5e03\u5386\u53f2\n")
	ctx := t.Context()
	project := agenttest.TestProject(t, s, "wiki-project")
	chat, err := s.Conversations.CreateInProject(ctx, "one", "\u9879\u76ee\u804a\u5929", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u4f7f\u7528\u9879\u76ee\u8d44\u6599"}); err != nil {
		t.Fatal(err)
	}
	refs := []chatlog.KnowledgeReference{{PageID: page.ID}}
	item, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u6539\u95ee\u53e6\u4e00\u9879", Mode: "queue", KnowledgeReferences: refs})
	if err != nil {
		t.Fatal(err)
	}
	queued := agenttest.QueueTest(t, s, chat.ID)
	if len(queued.Messages) != 1 || !slices.Equal(queued.Messages[0].KnowledgeReferences, refs) {
		t.Fatalf("queued references lost: %+v", queued.Messages)
	}
	result, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, item.MessageID, "withdraw", queued.Version)
	if err != nil || result.Withdrawn == nil || !slices.Equal(result.Withdrawn.KnowledgeReferences, refs) {
		t.Fatalf("withdrawn references lost: %+v, %v", result.Withdrawn, err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("cannot start project run: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	access, err := s.References.ActiveKnowledgeAccess(ctx, j)
	if err != nil || len(access.Sources) != 0 || !access.Writable {
		t.Fatalf("project defaults not applied as read-only: %+v, %v", access, err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u672c\u8f6e\u4ec5\u7528\u8fd9\u4e00\u9875", KnowledgeReferences: refs, WithdrawnMessageID: item.MessageID}); err != nil {
		t.Fatal(err)
	}
	if before, err := s.References.ActiveKnowledgeAccess(ctx, j); err != nil || !slices.Equal(before.Sources, access.Sources) {
		t.Fatalf("undelivered steering changed the active scopes: %+v, %v", before, err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	access, err = s.References.ActiveKnowledgeAccess(ctx, j)
	if err != nil || !slices.Equal(access.Sources, []knowledge.Reference{{PageID: page.ID}}) {
		t.Fatalf("explicit page reference did not override project defaults: %+v, %v", access, err)
	}
	access, err = s.References.ActiveKnowledgeAccess(ctx, j)
	if err != nil || !access.Enabled || !access.Writable || len(access.Sources) == 0 {
		t.Fatalf("isolated project lost account-level knowledge access: %+v, %v", access, err)
	}
}
