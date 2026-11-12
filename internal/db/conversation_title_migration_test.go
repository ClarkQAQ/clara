package db

import (
	"fmt"
	"testing"

	"clara-cloud/internal/db/query"
)

func TestConversationTitleMigrationPreservesExistingTitles(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	conn, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	files := []string{"owners.sql", "conversations.sql"}
	for version := 2; version <= 16; version++ {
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
INSERT INTO account_owners VALUES ('owner');
INSERT INTO conversations(id,account_id,title,kind,updated_at,temporary) VALUES
  ('existing','owner','手动标题','ordinary',1,0),
  ('default','owner','新聊天','ordinary',2,0),
  ('temporary','owner','临时标题','ordinary',3,1);
PRAGMA user_version=16;
`); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	database := store.For(Conversations)
	for id, title := range map[string]string{
		"existing": "手动标题", "default": "新聊天", "temporary": "临时标题",
	} {
		value, err := database.Q.Conversation(ctx, query.ConversationParams{AccountID: "owner", ID: id})
		if err != nil || value.Title != title {
			t.Errorf("%s: title = %q, want %q, err = %v", id, value.Title, title, err)
		}
	}
	var jobs int
	if err := database.QueryRowContext(ctx, "SELECT count(*) FROM conversation_title_jobs").Scan(&jobs); err != nil || jobs != 0 {
		t.Errorf("migrated title jobs = %d, want 0, err = %v", jobs, err)
	}
}
