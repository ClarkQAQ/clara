package db

import (
	"context"
	"fmt"
	"testing"
)

func TestResidentUpgradePreservesTranscriptContextQueueAndOutbox(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	conn, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	owners, _ := schemas.ReadFile("owners.sql")
	if _, err := conn.ExecContext(ctx, string(owners)); err != nil {
		t.Fatal(err)
	}
	for v := 1; v <= 5; v++ {
		file := "conversations.sql"
		if v > 1 {
			file = fmt.Sprintf("conversations_v%d.sql", v)
		}
		schema, err := schemas.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, string(schema)); err != nil {
			t.Fatal(err)
		}
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO account_owners VALUES('one');
 INSERT INTO conversations(id,account_id,title,kind,updated_at,context_floor) VALUES('resident','one','Clara','clara',1,50);
 INSERT INTO turns(rowid,id,conversation_id,state,started_at,checkpoint) VALUES(100,'complete','resident','completed',1,'{"History":[{"role":"user","content":[{"type":"text","text":"remember"}]}]}');
 INSERT INTO turns(rowid,id,conversation_id,state,started_at,checkpoint) VALUES(101,'running','resident','running',2,'{"History":[{"role":"user","content":[{"type":"text","text":"remember"}]}],"Effects":{"unknown":true}}');
 INSERT INTO messages(sequence,id,conversation_id,turn_id,role,body,reply_to,created_at) VALUES(42,'user','resident','complete','user','original','',1),(43,'complete:answer','resident','complete','assistant','reply','user',2),(44,'incoming','resident','running','channel','new message','',3);
 INSERT INTO turn_inputs VALUES('running','incoming',0);
 INSERT INTO submissions(id,conversation_id,role,body,mode,status,created_at) VALUES('queued','resident','user','queued input','queue','queued',4);
 INSERT INTO channel_bindings VALUES('binding','one','telegram','peer',x'01','hash',1,'');
 INSERT INTO channel_inputs VALUES('incoming','binding','reply-key');
 INSERT INTO channel_outbox(turn_id,binding_id,body,reply_key) VALUES('complete','binding','reply','reply-key');
 PRAGMA user_version=5;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		store, err := Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		database := store.For(Conversations)
		checks := map[string]int{
			"SELECT count(*) FROM resident_agents":                         1,
			"SELECT count(*) FROM resident_runs":                           2,
			"SELECT count(*) FROM turns":                                   0,
			"SELECT count(*) FROM messages":                                3,
			"SELECT count(*) FROM resident_events WHERE delivered=0":       2,
			"SELECT count(*) FROM turn_inputs WHERE message_id='incoming'": 1,
			"SELECT count(*) FROM channel_outbox WHERE id='complete' AND state='pending' AND message_id='complete:answer'": 1,
			"SELECT count(*) FROM messages WHERE id='incoming' AND channel_id='binding'":                                   1,
			"SELECT count(*) FROM messages WHERE id='user' AND sequence=42 AND body='original'":                            1,
			"SELECT count(*) FROM messages WHERE id='complete:answer' AND reply_to='user'":                                 1,
			"SELECT count(*) FROM agent_contexts WHERE instr(CAST(history AS TEXT),'remember')>0":                          1,
			"SELECT count(*) FROM resident_runs WHERE id='running' AND rowid=101 AND checkpoint IS NOT NULL":               1,
		}
		for query, want := range checks {
			var got int
			if err := database.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
				t.Fatalf("attempt %d %s: got %d want %d: %v", attempt, query, got, want, err)
			}
		}
		rows, err := database.QueryContext(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			t.Fatal(err)
		}
		if rows.Next() {
			t.Fatal("migration broke foreign keys")
		}
		rows.Close()
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
