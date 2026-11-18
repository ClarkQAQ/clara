package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"clara-cloud/internal/db/query"
)

func TestConversationChangesFollowCommittedWrites(t *testing.T) {
	ctx := context.Background()
	accounts, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer accounts.Close()
	store := accounts.For(Conversations)
	if _, err := store.ExecContext(ctx, `
		INSERT INTO account_owners(id) VALUES('owner'), ('other');
		INSERT INTO conversations(id, account_id, title, kind, updated_at)
		VALUES('chat', 'owner', '聊天', 'ordinary', 1), ('other-chat', 'other', '聊天', 'ordinary', 1);
		INSERT INTO turns(id, conversation_id, state, started_at) VALUES('turn', 'chat', 'completed', 1);
		INSERT INTO messages(id, conversation_id, turn_id, role, body, created_at)
		VALUES('reply', 'chat', 'turn', 'assistant', '回复', 1);`); err != nil {
		t.Fatal(err)
	}
	first := accounts.WatchConversationActivity("owner")
	defer first.Close()
	second := accounts.WatchConversationActivity("owner")
	defer second.Close()
	other := accounts.WatchConversationActivity("other")
	defer other.Close()
	if err := store.Transaction(ctx, func(*sql.Tx) error {
		first.SetConversations([]string{"chat"})
		second.SetConversations([]string{"chat"})
		other.SetConversations([]string{"other-chat"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	timeline, stop := store.WatchTimeline("chat")
	defer stop()
	otherTimeline, stopOther := store.WatchTimeline("other-chat")
	defer stopOther()

	rolledBack := errors.New("rollback test")
	if err := store.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE conversations SET title='未提交' WHERE id='chat';
			INSERT INTO events(conversation_id, turn_id, kind, body, created_at) VALUES('chat', '', 'message', '', 1);`); err != nil {
			return err
		}
		requireNoConversationWake(t, first.Changes)
		requireNoConversationWake(t, timeline)
		return rolledBack
	}); err != rolledBack {
		t.Fatal(err)
	}
	requireNoConversationWake(t, first.Changes)
	requireNoConversationWake(t, timeline)

	if sequence, err := store.Q.MarkConversationRead(ctx, query.MarkConversationReadParams{
		AccountID: "owner", ConversationID: "chat", ThroughMessageSequence: 1,
	}); err != nil || sequence != 1 {
		t.Fatalf("mark read = %d, %v", sequence, err)
	}
	requireConversationWake(t, first.Changes)
	requireConversationWake(t, second.Changes)
	requireNoConversationWake(t, other.Changes)
	requireNoConversationWake(t, timeline)

	if err := accounts.Atomic(ctx, []Module{Conversations}, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE conversations.turns SET state='running' WHERE id='turn';
			INSERT INTO conversations.events(conversation_id, turn_id, kind, body, created_at)
			VALUES('chat', 'turn', 'state', 'running', 2);`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	requireConversationWake(t, first.Changes)
	requireConversationWake(t, second.Changes)
	requireConversationWake(t, timeline)
	requireNoConversationWake(t, other.Changes)
	requireNoConversationWake(t, otherTimeline)
	events, err := store.Q.Events(ctx, query.EventsParams{ConversationID: "chat"})
	if err != nil || len(events) != 1 || events[0].Body != "running" {
		t.Fatalf("committed events = %+v, %v", events, err)
	}

	second.Close()
	if _, err := store.ExecContext(ctx, `DELETE FROM conversations WHERE id='chat'`); err != nil {
		t.Fatal(err)
	}
	requireConversationWake(t, first.Changes)
	requireConversationWake(t, timeline)
	requireNoConversationWake(t, second.Changes)
	requireNoConversationWake(t, other.Changes)
}

func requireConversationWake(t *testing.T, wake <-chan struct{}) {
	t.Helper()
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("expected a conversation change notification")
	}
}

func requireNoConversationWake(t *testing.T, wake <-chan struct{}) {
	t.Helper()
	select {
	case <-wake:
		t.Fatal("unexpected conversation change notification")
	default:
	}
}
