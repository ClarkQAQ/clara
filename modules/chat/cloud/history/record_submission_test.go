package history_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/queueoperation"
	"clara/ent/cloud/submission"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/modules/chat/cloud/history"
)

func TestRecordSubmission(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	allowed := true
	resolve := func(ctx context.Context, client *ent.Client, account string, fields map[string]string) (string, error) {
		if !allowed || account != "one" || fields["recordId"] != "a" {
			return "", fs.ErrPermission
		}
		return "card a", nil
	}
	linkError := errors.New("link failed")
	failLink := true
	history.InstallCardProvider(t, resolve, func(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, item *ent.Submission, fields map[string]string) error {
		if chat.Temporary || chat.ID != item.ConversationID || fields["recordId"] != "a" {
			t.Fatalf("invalid link %v %v %v", chat, item, fields)
		}
		// Use a unique, transactional row as a stand-in for the provider's link table.
		if err := tx.QueueOperation.Create().SetConversationID(chat.ID).SetRequestID("link-" + item.Key).
			SetFingerprint(fields["recordId"]).SetResult("{}").Exec(ctx); err != nil {
			return err
		}
		if failLink {
			return linkError
		}
		return nil
	})
	meta := json.RawMessage(`{"context":{"kind":"card","recordId":"a"}}`)
	chat, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "legacy-record", meta)
	if err != nil {
		t.Fatal(err)
	}
	links := func() int {
		return s.DB.QueueOperation.Query().Where(queueoperation.RequestIDHasPrefix("link-")).CountX(ctx)
	}
	first := chats.SubmitInput{Text: "first", RequestID: "first"}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, first); !errors.Is(err, linkError) {
		t.Fatalf("link error: %v", err)
	}
	if links() != 0 || s.DB.Submission.Query().Where(submission.ConversationIDEQ(chat.ID)).ExistX(ctx) {
		t.Fatal("failed link left partial data")
	}
	failLink = false
	started, err := s.Conversations.Submit(ctx, "one", chat.ID, first)
	if err != nil || links() != 1 {
		t.Fatal(started, err)
	}
	next := chats.SubmitInput{Text: "next", RequestID: "next", Mode: "queue"}
	queued, err := s.Conversations.Submit(ctx, "one", chat.ID, next)
	if err != nil || links() != 2 {
		t.Fatal(queued, err)
	}
	frozen := s.DB.Submission.Query().Where(submission.KeyEQ(queued.MessageID)).OnlyX(ctx)
	if string(frozen.KnowledgeContext) != `{"recordId":"a","kind":"card"}` {
		t.Fatalf("unexpected stored identity %s", frozen.KnowledgeContext)
	}
	if _, err := s.Conversations.Update(ctx, "one", chat.ID, nil, nil, nil, false, json.RawMessage(`{"context":null}`)); err != nil {
		t.Fatal(err)
	}
	next.KnowledgeContext = &chatlog.KnowledgeReference{Record: `{"kind":"card","recordId":"a"}`}
	retry, err := s.Conversations.Submit(ctx, "one", chat.ID, next)
	if err != nil || retry.MessageID != queued.MessageID || links() != 2 {
		t.Fatalf("reordered retry: %+v %v", retry, err)
	}
	// Simulate an existing fork's receipt, with a struct rather than map order.
	hash := func(in chats.SubmitInput) string {
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	if frozen.Fingerprint != hash(next) {
		t.Fatal("new receipt no longer matches the native field order")
	}
	legacy := next
	legacy.KnowledgeContext = &chatlog.KnowledgeReference{Record: `{"recordId":"a","kind":"card"}`}
	s.DB.Submission.UpdateOneID(frozen.ID).SetFingerprint(hash(legacy)).ExecX(ctx)
	if retry, err := s.Conversations.Submit(ctx, "one", chat.ID, next); err != nil || retry.MessageID != queued.MessageID || links() != 2 {
		t.Fatalf("legacy receipt: %+v %v", retry, err)
	}
	changed := next
	changed.Text = "different"
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, changed); err == nil {
		t.Fatal("legacy receipt accepted different text")
	}
	queue, err := s.Conversations.MessageQueue(ctx, "one", chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	withdraw := func() error {
		_, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, queued.MessageID, "withdraw", queue.Version, "withdraw-card")
		return err
	}
	allowed = false
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, first); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unauthorized retry: %v", err)
	}
	if err := withdraw(); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unauthorized withdrawal: %v", err)
	}
	allowed = true
	if err := withdraw(); err != nil {
		t.Fatal(err)
	}
	resend := chats.SubmitInput{Text: "edited", RequestID: "resend", Mode: "queue", WithdrawnMessageID: queued.MessageID,
		KnowledgeContext: &chatlog.KnowledgeReference{Record: `{"kind":"card","recordId":"b"}`}}
	allowed = false
	if err := withdraw(); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unauthorized withdrawal replay: %v", err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, resend); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unauthorized resend: %v", err)
	}
	allowed = true
	resent, err := s.Conversations.Submit(ctx, "one", chat.ID, resend)
	if err != nil || links() != 3 {
		t.Fatal(resent, err)
	}
	resend.KnowledgeContext = &chatlog.KnowledgeReference{}
	if retry, err := s.Conversations.Submit(ctx, "one", chat.ID, resend); err != nil || retry.MessageID != resent.MessageID || links() != 3 {
		t.Fatalf("resend retry changed target: %+v %v", retry, err)
	}
	stored := s.DB.Submission.Query().Where(submission.KeyEQ(resent.MessageID)).OnlyX(ctx)
	if string(stored.KnowledgeContext) != string(frozen.KnowledgeContext) {
		t.Fatalf("resend drifted to %s", stored.KnowledgeContext)
	}
	temporary, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "", "temporary-record", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", temporary.ID, first); err != nil || links() != 3 {
		t.Fatalf("temporary chat created a link: %v", err)
	}
}

func TestRecordRecoveryAfterAccessChange(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	allowed := true
	history.InstallCardProvider(t, func(context.Context, *ent.Client, string, map[string]string) (string, error) {
		if !allowed {
			return "", fs.ErrPermission
		}
		return "card a", nil
	}, nil)
	meta := json.RawMessage(`{"context":{"kind":"card","recordId":"a"}}`)
	chat, err := s.Conversations.CreateInProject(ctx, "one", "", false, "", "recovery-record", meta)
	if err != nil {
		t.Fatal(err)
	}
	send := func() (string, error) {
		return s.Conversations.Send(ctx, "one", chat.ID, "direct", "", "direct", "user")
	}
	turn, err := send()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Stop(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	allowed = false
	if _, err := send(); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unauthorized direct retry: %v", err)
	}
	edit := &chats.TurnInputEdit{MessageID: chatlog.InputMessageKey(chat.ID, "user", "direct", "", false), Text: "changed", RequestID: "edit"}
	for _, attempt := range []*chats.TurnInputEdit{nil, edit} {
		if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, turn, "", nil, attempt); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("unauthorized regeneration (%+v): %v", attempt, err)
		}
	}
	allowed = true
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, turn, "", nil, nil); err != nil {
		t.Fatalf("restored access: %v", err)
	}
}
