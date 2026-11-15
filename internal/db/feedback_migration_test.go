package db

import (
	"fmt"
	"testing"

	"clara-cloud/internal/db/query"
)

func TestMessageFeedbackUpgradeKeepsOldDislikes(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	conn, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	files := []string{"owners.sql", "conversations.sql"}
	for version := 2; version <= 21; version++ {
		files = append(files, fmt.Sprintf("conversations_v%d.sql", version))
	}
	for _, file := range files {
		schema, err := schemas.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, string(schema)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO account_owners VALUES ('one');
INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES ('chat','one','旧会话','ordinary',5);
INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at,disliked) VALUES
  ('disliked','chat','','assistant','旧回复',2,1), ('neutral','chat','','assistant','未评价回复',3,0);
INSERT INTO events(conversation_id,turn_id,kind,body,created_at) VALUES ('chat','','feedback','{"id":"disliked","disliked":true}',4);
PRAGMA user_version=21;`); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	q := store.For(Conversations).Q
	for id, want := range map[string]int64{"disliked": 2, "neutral": 0} {
		got, err := q.AgentFeedbackTarget(ctx, query.AgentFeedbackTargetParams{MessageID: id, ConversationID: "chat"})
		if err != nil || got.Feedback != want || got.FeedbackRevision != 0 {
			t.Fatalf("legacy feedback %s = %+v, %v", id, got, err)
		}
	}
	entries, err := q.ListMessageFeedback(ctx, query.ListMessageFeedbackParams{Feedback: -1, PageSize: 10})
	if err != nil || len(entries) != 0 {
		t.Fatalf("legacy feedback entries = %+v, %v", entries, err)
	}
}
