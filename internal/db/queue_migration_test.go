package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"clara-cloud/internal/db/query"
)

func TestComposerAndQueueUpgradePreservesExistingData(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	for _, fixture := range []struct {
		module  Module
		version int
	}{{Accounts, 3}, {Conversations, 4}} {
		conn, err := openPool(root, fixture.module)
		if err != nil {
			t.Fatal(err)
		}
		if fixture.module == Conversations {
			owners, err := schemas.ReadFile("owners.sql")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, string(owners)); err != nil {
				t.Fatal(err)
			}
		}
		for version := 1; version <= fixture.version; version++ {
			name := string(fixture.module) + ".sql"
			if version > 1 {
				name = fmt.Sprintf("%s_v%d.sql", fixture.module, version)
			}
			schema, err := schemas.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, string(schema)); err != nil {
				t.Fatal(err)
			}
		}
		if fixture.module == Accounts {
			if _, err := conn.ExecContext(ctx, `INSERT INTO accounts(id,email,password_hash,created_at) VALUES('owner','owner@queue.test','hash',1);
    INSERT INTO account_preferences(account_id,appearance,sidebar,appearance_version,sidebar_version) VALUES('owner','{"mode":"dark"}','{"sort":"updated"}',7,9)`); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := conn.ExecContext(ctx, `INSERT INTO account_owners(id) VALUES('owner');
    INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES('chat','owner','existing','ordinary',1);
    INSERT INTO turns(id,conversation_id,state,started_at) VALUES('turn','chat','running',1);
    INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES('message','chat','turn','user','existing input',1);
    INSERT INTO turn_inputs(turn_id,message_id) VALUES('turn','message')`); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", fixture.version)); err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var appearance, sidebar string
	var av, sv, cv int
	if err := store.QueryRowContext(ctx, "SELECT appearance,sidebar,appearance_version,sidebar_version,composer_version FROM account_preferences WHERE account_id='owner'").Scan(&appearance, &sidebar, &av, &sv, &cv); err != nil {
		t.Fatal(err)
	}
	if appearance != `{"mode":"dark"}` || sidebar != `{"sort":"updated"}` || av != 7 || sv != 9 || cv != 0 {
		t.Fatal("existing preferences were changed")
	}
	var paused, version, delivered int
	var body string
	if err := store.For(Conversations).QueryRowContext(ctx, `SELECT c.queue_paused,c.queue_version,i.delivered,m.body FROM conversations c JOIN messages m ON m.conversation_id=c.id JOIN turn_inputs i ON i.message_id=m.id WHERE c.id='chat'`).Scan(&paused, &version, &delivered, &body); err != nil {
		t.Fatal(err)
	}
	if paused != 0 || version != 0 || delivered != 0 || body != "existing input" {
		t.Fatal("migration lost pending input")
	}
}

func TestQueueOperationsUpgradeFromV13(t *testing.T) {
	for _, fixture := range []struct {
		name          string
		hasOperations bool
	}{
		{name: "missing table"},
		{name: "existing receipt", hasOperations: true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			seedQueueOperationsV13(t, root, fixture.hasOperations)

			store, err := Open(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			database := store.For(Conversations)
			var version int
			if err := database.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 19 {
				t.Fatalf("schema version = %d, err = %v", version, err)
			}
			state, err := database.Q.AgentQueueState(ctx, "chat")
			if err != nil || state.QueuePaused != 1 || state.QueueVersion != 7 {
				t.Fatalf("queue state = %+v, err = %v", state, err)
			}
			messages, err := database.Q.AgentQueuedSubmissions(ctx, "chat")
			if err != nil || len(messages) != 1 || messages[0].ID != "pending" || messages[0].Body != "pending input" {
				t.Fatalf("queued messages = %+v, err = %v", messages, err)
			}

			previousKey := query.AgentQueueOperationParams{ConversationID: "chat", RequestID: "previous"}
			receipt, err := database.Q.AgentQueueOperation(ctx, previousKey)
			if fixture.hasOperations {
				if err != nil || receipt.Fingerprint != "remove:old:6" || receipt.Result != `{"Queue":{"Version":7}}` {
					t.Fatalf("existing receipt = %+v, err = %v", receipt, err)
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("expected an empty receipt table, got %v", err)
			}

			insert := query.InsertAgentQueueOperationParams{
				ConversationID: "chat", RequestID: "new", Fingerprint: "steer:pending:7", Result: `{"Queue":{"Version":8}}`,
			}
			if err := database.Q.InsertAgentQueueOperation(ctx, insert); err != nil {
				t.Fatal(err)
			}
			newKey := query.AgentQueueOperationParams{ConversationID: insert.ConversationID, RequestID: insert.RequestID}
			receipt, err = database.Q.AgentQueueOperation(ctx, newKey)
			if err != nil || receipt.Fingerprint != insert.Fingerprint || receipt.Result != insert.Result {
				t.Fatalf("new receipt = %+v, err = %v", receipt, err)
			}
			if err := database.Q.InsertAgentQueueOperation(ctx, insert); err == nil {
				t.Fatal("duplicate receipt was accepted")
			}
			if _, err := database.ExecContext(ctx, "DELETE FROM conversations WHERE id='chat'"); err != nil {
				t.Fatal(err)
			}
			if _, err := database.Q.AgentQueueOperation(ctx, newKey); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("expected conversation deletion to remove its receipt, got %v", err)
			}
		})
	}
}

func seedQueueOperationsV13(t *testing.T, root string, hasOperations bool) {
	t.Helper()
	ctx := t.Context()
	conn, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	files := []string{"owners.sql", "conversations.sql"}
	for version := 2; version <= 13; version++ {
		files = append(files, fmt.Sprintf("conversations_v%d.sql", version))
	}
	for _, name := range files {
		schema, err := schemas.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, string(schema)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO account_owners(id) VALUES('owner');
INSERT INTO conversations(id,account_id,title,kind,updated_at,queue_paused,queue_version)
  VALUES('chat','owner','existing','ordinary',1,1,7);
INSERT INTO submissions(id,conversation_id,body,mode,status,created_at)
  VALUES('pending','chat','pending input','queue','queued',1);
PRAGMA user_version=13;
`); err != nil {
		t.Fatal(err)
	}
	// Some databases reached v13 before the receipt table was added to v5.
	if !hasOperations {
		if _, err := conn.ExecContext(ctx, "DROP TABLE queue_operations"); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO queue_operations(conversation_id,request_id,fingerprint,result)
  VALUES('chat','previous','remove:old:6','{"Queue":{"Version":7}}');
`); err != nil {
		t.Fatal(err)
	}
}
