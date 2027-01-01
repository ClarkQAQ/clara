package conversation_test

import (
	"encoding/json"
	"errors"
	"testing"

	"clara/ent/cloud/message"
	sessiontools "clara/internal/selected/agent/agent/session"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
)

func TestConversationMetadataMergeAndCreateRetry(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	initial := json.RawMessage(`{"plugin":{"items":[1,2],"keep":true},"context":{"kind":"future","opaque":{"x":1}}}`)
	chat, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "meta-draft", initial)
	if err != nil {
		t.Fatal(err)
	}
	patch := json.RawMessage(`{"plugin":{"items":[3],"keep":null,"extra":"preserved"},"context":{"opaque":{"y":2}}}`)
	updated, err := s.Conversations.Update(ctx, "one", chat.ID, nil, nil, nil, false, patch)
	if err != nil {
		t.Fatal(err)
	}
	expected := json.RawMessage(`{"plugin":{"items":[3],"extra":"preserved"},"context":{"kind":"future","opaque":{"x":1,"y":2}}}`)
	if !chats.EqualConversationMeta(updated.Meta, expected) {
		t.Fatalf("metadata patch lost unknown fields: %s", updated.Meta)
	}
	retry, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "meta-draft",
		json.RawMessage(`{"context":{"opaque":{"x":1},"kind":"future"},"plugin":{"keep":true,"items":[1,2]}}`))
	if err != nil || retry.ID != chat.ID || !chats.EqualConversationMeta(retry.Meta, expected) {
		t.Fatalf("retry compared live metadata instead of the creation snapshot: %+v, %v", retry, err)
	}
	if _, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "meta-draft", expected); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("creation accepted conflicting metadata: %v", err)
	}
	branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "", "")
	if err != nil || !chats.EqualConversationMeta(branch.Meta, expected) {
		t.Fatalf("branch lost metadata: %+v, %v", branch, err)
	}
	if _, err := s.Conversations.Update(ctx, "one", branch.ID, nil, nil, nil, false, json.RawMessage(`{"context":null}`)); err != nil {
		t.Fatal(err)
	}
	source, err := s.Conversations.Get(ctx, "one", chat.ID)
	if err != nil || !chats.EqualConversationMeta(source.Meta, expected) {
		t.Fatalf("branch metadata affected source: %+v, %v", source, err)
	}
	for _, invalid := range []string{`null`, `[]`, `{"context":[]}`, `{"context":{"kind":"knowledge"}}`} {
		if _, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "", json.RawMessage(invalid)); !errors.Is(err, host.ErrInvalid) {
			t.Fatalf("invalid metadata %s: %v", invalid, err)
		}
	}
	if _, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "", json.RawMessage(`{"context":{"kind":"future","spaceId":{"other":"shape"}}}`)); err != nil {
		t.Fatalf("unknown context kind was interpreted as knowledge: %v", err)
	}
}

func TestKnowledgeContextFreezesAcrossQueueAndRetry(t *testing.T) {
	s, _, page := agenttest.TestKnowledge(t, "\u4e0a\u4e0b\u6587\u6d4b\u8bd5")
	ctx := t.Context()
	meta := func(page string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"context": map[string]string{"kind": "knowledge", "pageId": page}})
		return raw
	}
	chat, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "context-draft", meta(page.ID))
	if err != nil {
		t.Fatal(err)
	}
	first := chats.SubmitInput{Text: "\u5148\u5904\u7406\u8fd9\u4e00\u9875", RequestID: "context-first"}
	started, err := s.Conversations.Submit(ctx, "one", chat.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u7a0d\u540e\u7ee7\u7eed", RequestID: "context-queued", Mode: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Update(ctx, "one", chat.ID, nil, nil, nil, false, json.RawMessage(`{"context":null}`)); err != nil {
		t.Fatal(err)
	}
	retry, err := s.Conversations.Submit(ctx, "one", chat.ID, first)
	if err != nil || retry.MessageID != started.MessageID {
		t.Fatalf("retry drifted to updated defaults: %+v, %v", retry, err)
	}
	conflict := first
	conflict.KnowledgeContext = &chatlog.KnowledgeReference{PageID: "different"}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, conflict); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("same request accepted a different context: %v", err)
	}
	stored, err := s.DB.Message.Query().Where(message.KeyEQ(started.MessageID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := chatlog.DecodeKnowledgeContext(stored.KnowledgeContext)
	if err != nil || frozen == nil || frozen.PageID != page.ID {
		t.Fatalf("delivered context was not frozen: %+v, %v", frozen, err)
	}
	queue, err := s.Conversations.MessageQueue(ctx, "one", chat.ID)
	if err != nil || len(queue.Messages) != 1 || queue.Messages[0].KnowledgeContext.PageID != page.ID {
		t.Fatalf("queued context was not frozen: %+v, %v", queue, err)
	}
	withdrawn, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, queued.MessageID, "withdraw", queue.Version, "withdraw-context")
	if err != nil || withdrawn.Withdrawn == nil || withdrawn.Withdrawn.KnowledgeContext.PageID != page.ID {
		t.Fatalf("withdrawal lost context: %+v, %v", withdrawn, err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u91cd\u65b0\u6392\u961f", RequestID: "resend-context", Mode: "queue", WithdrawnMessageID: queued.MessageID, KnowledgeContext: &chatlog.KnowledgeReference{PageID: "different"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u4e0d\u7528\u9ed8\u8ba4\u8d44\u6599", RequestID: "empty-context", Mode: "queue", KnowledgeContext: &chatlog.KnowledgeReference{}}); err != nil {
		t.Fatal(err)
	}
	queue, err = s.Conversations.MessageQueue(ctx, "one", chat.ID)
	if err != nil || len(queue.Messages) != 2 || queue.Messages[0].KnowledgeContext.PageID != page.ID || *queue.Messages[1].KnowledgeContext != (chatlog.KnowledgeReference{}) {
		t.Fatalf("resend or explicit empty context drifted: %+v, %v", queue, err)
	}
	if _, err := s.Conversations.Send(ctx, "one", chat.ID, "\u65e7\u5165\u53e3\u4e5f\u6cbf\u7528\u9ed8\u8ba4\u7a7a\u95f4", "", "direct-context", "user"); err != nil {
		t.Fatal(err)
	}
	directID := chatlog.InputMessageKey(chat.ID, "user", "direct-context", "", false)
	direct, err := s.DB.Message.Query().Where(message.KeyEQ(directID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err = chatlog.DecodeKnowledgeContext(direct.KnowledgeContext)
	if err != nil || frozen != nil {
		t.Fatalf("legacy input path lost its default context: %+v, %v", frozen, err)
	}
}

func TestKnowledgeDefaultsAreIndependentOfFileWorkspace(t *testing.T) {
	s, _, page := agenttest.TestKnowledge(t, "\u5de5\u4f5c\u533a\u8d44\u6599")
	ctx := t.Context()
	meta, _ := json.Marshal(map[string]any{"context": map[string]string{"kind": "knowledge", "pageId": page.ID}})
	if _, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "", "temporary-knowledge-default", meta); err != nil {
		t.Fatalf("temporary chat rejected a knowledge default: %v", err)
	}
	project := agenttest.TestProject(t, s, "isolated-knowledge-default")
	if _, err := s.Conversations.CreateInProject(ctx, "one", "", false, project.ID, "isolated-knowledge-default", meta); err != nil {
		t.Fatalf("file workspace isolation restricted knowledge defaults: %v", err)
	}
	resident, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Update(ctx, "one", resident.ID, nil, nil, nil, false, meta); err != nil {
		t.Fatalf("Clara rejected a knowledge default: %v", err)
	}
}

func TestLegacySubmissionRetryPreservesKnowledgeContext(t *testing.T) {
	s, _, page := agenttest.TestKnowledge(t, "\u65e7\u6d88\u606f\u91cd\u8bd5")
	ctx := t.Context()
	meta, _ := json.Marshal(map[string]any{"context": map[string]string{"kind": "knowledge", "pageId": page.ID}})
	chat, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "legacy-context-draft", meta)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.Send(ctx, "one", chat.ID, "\u6cbf\u7528\u8fd9\u4e00\u9875", "", "legacy-context-retry", "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Update(ctx, "one", chat.ID, nil, nil, nil, false, json.RawMessage(`{"context":null}`)); err != nil {
		t.Fatal(err)
	}
	retry, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u6cbf\u7528\u8fd9\u4e00\u9875", RequestID: "legacy-context-retry"})
	if err != nil || retry.TurnID != turn {
		t.Fatalf("legacy retry used the changed conversation default: %+v, %v", retry, err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u6cbf\u7528\u8fd9\u4e00\u9875", RequestID: "legacy-context-retry", KnowledgeContext: &chatlog.KnowledgeReference{PageID: "different"}}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("legacy retry accepted an explicitly different context: %v", err)
	}
	stored, err := s.DB.Message.Query().Where(message.KeyEQ(retry.MessageID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := chatlog.DecodeKnowledgeContext(stored.KnowledgeContext)
	if err != nil || frozen == nil || frozen.PageID != page.ID {
		t.Fatalf("legacy retry overwrote its original context: %+v, %v", frozen, err)
	}
}

func TestDelegationFreezesTargetKnowledgeDefault(t *testing.T) {
	s, _, page := agenttest.TestKnowledge(t, "\u59d4\u6d3e\u76ee\u6807\u8d44\u6599")
	ctx := t.Context()
	supervisor, _ := agenttest.SupervisorTest(t, s)
	meta, _ := json.Marshal(map[string]any{"context": map[string]string{"kind": "knowledge", "pageId": page.ID}})
	chat, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "delegated-context-draft", meta)
	if err != nil {
		t.Fatal(err)
	}
	input := sessiontools.Request{Action: "send", ID: chat.ID, Text: "\u6574\u7406\u5f53\u524d\u8d44\u6599", Mode: "steer"}
	dispatched, err := s.SessionTools.DispatchMessage(ctx, supervisor, "default-context-dispatch", input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Update(ctx, "one", chat.ID, nil, nil, nil, false, json.RawMessage(`{"context":null}`)); err != nil {
		t.Fatal(err)
	}
	retry, err := s.SessionTools.DispatchMessage(ctx, supervisor, "default-context-dispatch", input)
	if err != nil || retry.MessageID != dispatched.MessageID {
		t.Fatalf("delegation retry drifted after a metadata change: %+v, %v", retry, err)
	}
	stored, err := s.DB.Message.Query().Where(message.KeyEQ(dispatched.MessageID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := chatlog.DecodeKnowledgeContext(stored.KnowledgeContext)
	if err != nil || stored.Role != "clara" || frozen == nil || frozen.PageID != page.ID {
		t.Fatalf("delegation lost the target's frozen default: %+v, %+v, %v", stored, frozen, err)
	}
	if _, err := s.Conversations.SubmitFrom(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u4f2a\u9020\u76ee\u6807", KnowledgeContext: &chatlog.KnowledgeReference{PageID: "different"}},
		&chats.DispatchSource{Agent: supervisor.Conversation, Run: supervisor.Turn, Call: "explicit-context-dispatch"}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("delegation source supplied its own knowledge context: %v", err)
	}
}
