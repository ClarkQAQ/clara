package db

import (
	"fmt"
	"testing"

	"clara-cloud/internal/db/query"
)

func TestConversationBranchMigrationRecoversImmediateSource(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	conn, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	files := []string{"owners.sql", "conversations.sql"}
	for version := 2; version <= 15; version++ {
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
	if _, err := conn.ExecContext(ctx, `
INSERT INTO account_owners VALUES ('one'), ('two');
INSERT INTO conversations(id,account_id,title,kind,updated_at,seed) VALUES
  ('source','one','原会话','ordinary',1,NULL),
  ('branch','one','已改名的分支','ordinary',2,NULL),
  ('nested','one','再次分支','ordinary',3,'[]'),
  ('orphan','one','源会话已删','ordinary',4,'[]'),
  ('empty','one','空分支','ordinary',5,'[]'),
  ('unrelated','two','其他账号','ordinary',6,NULL);
INSERT INTO messages(sequence,id,conversation_id,turn_id,role,body,created_at) VALUES
  (1,'source-reply','source','source-turn','assistant','回复',1),
  (2,'branch:source-reply','branch','','assistant','回复',1),
  (3,'branch-reply','branch','branch-turn','assistant','新增回复',2),
  (4,'nested:branch:source-reply','nested','','assistant','回复',1),
  (5,'nested:branch-reply','nested','','assistant','新增回复',2),
  (6,'orphan:missing-reply','orphan','','assistant','找不到原消息',3),
  (7,'unrelated:source-reply','unrelated','','assistant','其他账号的消息',4);
PRAGMA user_version=15;
`); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	database := store.For(Conversations)
	for _, want := range []struct {
		id, account, source, title string
		sequence                   int64
	}{
		{id: "source", account: "one"},
		{id: "branch", account: "one", source: "source", title: "原会话", sequence: 2},
		{id: "nested", account: "one", source: "branch", title: "已改名的分支", sequence: 5},
		{id: "orphan", account: "one"},
		{id: "empty", account: "one"},
		{id: "unrelated", account: "two"},
	} {
		got, err := database.Q.Conversation(ctx, query.ConversationParams{ID: want.id, AccountID: want.account})
		if err != nil || got.BranchSourceID != want.source || got.BranchSourceTitle != want.title ||
			got.BranchAfterMessageSequence != want.sequence {
			t.Errorf("%s: source=%q title=%q sequence=%d, err=%v", want.id,
				got.BranchSourceID, got.BranchSourceTitle, got.BranchAfterMessageSequence, err)
		}
	}
}
