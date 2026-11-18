package db

import (
	"bytes"
	"context"
	"fmt"
	"testing"
)

func TestDelegationUpgradePreservesVersionSevenData(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	conn, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	owners, err := schemas.ReadFile("owners.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, string(owners)); err != nil {
		t.Fatal(err)
	}
	for v := 1; v <= 7; v++ {
		name := "conversations.sql"
		if v > 1 {
			name = fmt.Sprintf("conversations_v%d.sql", v)
		}
		raw, err := schemas.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if v == 7 {
			raw = bytes.ReplaceAll(raw, []byte("CAST(rowid AS INTEGER)"), []byte("rowid"))
		}
		if _, err := conn.ExecContext(ctx, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO account_owners VALUES('one');
 INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES('clara','one','Clara','clara',1),('chat','one','Chat','ordinary',1);
 UPDATE agent_contexts SET history='[{"role":"user","content":[{"type":"text","text":"old context"}]}]',version=4 WHERE owner_id='chat';
 INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES('legacy','chat','','clara','old dispatch',1);
 INSERT INTO submissions(id,conversation_id,role,body,mode,status,created_at) VALUES('queue','chat','user','pending','queue','queued',2);
 PRAGMA user_version=7;`); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	for range 2 {
		store, err := Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		c := store.For(Conversations)
		checks := map[string]int{
			"PRAGMA user_version": 28,
			"SELECT count(*) FROM agent_contexts WHERE owner_id='chat' AND version=4 AND instr(history,'old context')>0 AND prompt_window IS NULL": 1,
			"SELECT count(*) FROM messages WHERE id='legacy' AND source_agent_id='' AND source_name='' AND callback=''":                            1,
			"SELECT count(*) FROM submissions WHERE id='queue' AND status='queued' AND role='user' AND source_agent_id=''":                         1,
			"SELECT count(*) FROM delegations":    0,
			"SELECT count(*) FROM question_waits": 0,
		}
		for sql, want := range checks {
			var got int
			if err := c.QueryRowContext(ctx, sql).Scan(&got); err != nil || got != want {
				t.Fatalf("%s: %d %v", sql, got, err)
			}
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
