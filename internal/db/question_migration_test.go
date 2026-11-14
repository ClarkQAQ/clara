package db

import (
	"fmt"
	"testing"
)

func TestQuestionMigrationPreservesPendingAndAnsweredWaits(t *testing.T) {
	ctx := t.Context()
	conn, err := openPool(t.TempDir(), Conversations)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	files := []string{"owners.sql", "conversations.sql"}
	for version := 2; version <= 19; version++ {
		files = append(files, fmt.Sprintf("conversations_v%d.sql", version))
	}
	apply := func(file string) {
		t.Helper()
		schema, err := schemas.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, string(schema)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	for _, file := range files {
		apply(file)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO account_owners VALUES ('owner');
INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES ('chat','owner','等待作答','ordinary',1);
INSERT INTO events(sequence,conversation_id,turn_id,kind,body,created_at) VALUES
  (1,'chat','pending','question','[{"id":"q","text":"还在等待吗？"}]',100),
  (2,'chat','answered','question','[{"id":"q","text":"已回答了吗？"}]',200),
  (3,'chat','answered','question.answered','{"q":"是"}',300);
INSERT INTO question_waits(turn_id,conversation_id,call_id,sequence) VALUES
  ('pending','chat','c1',1),('answered','chat','c2',2);
INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES ('old','chat','pending','user','旧消息',10);
`); err != nil {
		t.Fatal(err)
	}
	apply("conversations_v20.sql")
	for _, item := range []struct {
		turn, answers string
		resolvedAt    int64
	}{
		{"pending", "{}", 0},
		{"answered", `{"q":"是"}`, 300},
	} {
		var deadline, resolvedAt int64
		var answers string
		err := conn.QueryRowContext(ctx, `SELECT deadline_ms,resolved_at,answers FROM question_waits WHERE turn_id=?`, item.turn).
			Scan(&deadline, &resolvedAt, &answers)
		if err != nil || deadline != 0 || resolvedAt != item.resolvedAt || answers != item.answers {
			t.Fatalf("%s: deadline=%d resolved=%d answers=%q error=%v", item.turn, deadline, resolvedAt, answers, err)
		}
	}
	var quote string
	if err := conn.QueryRowContext(ctx, `SELECT question_quote FROM messages WHERE id='old'`).Scan(&quote); err != nil || quote != "" {
		t.Fatalf("legacy message quote=%q error=%v", quote, err)
	}
}
