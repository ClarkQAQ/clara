package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestModuleIsolationAndAtomicRollback(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, module := range modules {
		if _, err := os.Stat(filepath.Join(root, string(module)+".sqlite3")); err != nil {
			t.Fatal(err)
		}
		var mode string
		if err := store.For(module).QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "delete" {
			t.Fatalf("%s: %q %v", module, mode, err)
		}
	}
	rollback := errors.New("injected audit failure")
	err = store.Atomic(ctx, append(OwnerModules(), Audit), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO accounts(id,email,password_hash,created_at) VALUES('owner','owner@example.test','',0)"); err != nil {
			return err
		}
		if err := AddOwners(ctx, tx, "owner"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO audit.audit_entries(actor_id,identity_id,action,target_id,created_at) VALUES('test','test','test','owner',0)"); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	for _, module := range append(OwnerModules(), Accounts, Audit) {
		table := "account_owners"
		switch module {
		case Accounts:
			table = "accounts"
		case Audit:
			table = "audit_entries"
		}
		var count int
		if err := store.For(module).QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s has %d rows: %v", module, count, err)
		}
	}
}

func TestRejectLegacyRootWithoutChangingIt(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "clara.sqlite3")
	if err := os.WriteFile(path, []byte("legacy"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), root); err == nil {
		t.Fatal("legacy directory accepted")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("legacy directory changed: %v %v", entries, err)
	}
}

func TestObservabilityUpgradePreservesExistingRows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	for module, insert := range map[Module]string{
		Accounts: "INSERT INTO accounts(id,email,password_hash,created_at) VALUES('legacy','legacy@test.local','hash',1)",
		Requests: "INSERT INTO request_logs(account_id,alias,protocol,state,created_at) VALUES('legacy','model','responses','running',1)",
		Audit:    "INSERT INTO audit_entries(actor_id,identity_id,action,target_id,created_at) VALUES('legacy','legacy','account.update','legacy',1)",
	} {
		schema, err := schemas.ReadFile(string(module) + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		conn, err := openPool(dir, module)
		if err != nil {
			t.Fatal(err)
		}
		_, err = conn.ExecContext(ctx, string(schema)+"\n"+insert+"; PRAGMA user_version=1;")
		_ = conn.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var name string
	if err := root.QueryRowContext(ctx, "SELECT display_name FROM accounts WHERE id='legacy'").Scan(&name); err != nil || name != "" {
		t.Fatalf("legacy account: %q %v", name, err)
	}
	if err := root.For(Requests).QueryRowContext(ctx, "SELECT account_name FROM request_logs WHERE account_id='legacy'").Scan(&name); err != nil || name != "" {
		t.Fatalf("legacy request: %q %v", name, err)
	}
	var enabled bool
	if err := root.For(Requests).QueryRowContext(ctx, "SELECT record_bodies FROM request_settings").Scan(&enabled); err != nil || !enabled {
		t.Fatalf("capture default: %v %v", enabled, err)
	}
	if err := root.For(Audit).QueryRowContext(ctx, "SELECT actor_name FROM audit_entries WHERE actor_id='legacy'").Scan(&name); err != nil || name != "" {
		t.Fatalf("legacy audit: %q %v", name, err)
	}
}

func TestConversationUpgradePreservesLegacyTurnAndMessage(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	conn, err := openPool(dir, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	owners, err := schemas.ReadFile("owners.sql")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := schemas.ReadFile("conversations.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.ExecContext(ctx, string(owners)+string(schema)+`
	INSERT INTO account_owners(id) VALUES('legacy');
	INSERT INTO conversations(id,account_id,title,kind,plan_mode,updated_at) VALUES('chat','legacy','旧聊天','ordinary',1,10);
	INSERT INTO turns(id,conversation_id,state,started_at,finished_at) VALUES('turn','chat','completed',5,10);
	INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES('msg','chat','turn','assistant','旧回复',10);
	PRAGMA user_version=1;`)
	_ = conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	root, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var mode sql.NullBool
	var disliked, proposal bool
	var body string
	err = root.For(Conversations).QueryRowContext(ctx, `SELECT t.plan_mode,m.disliked,m.plan_proposal,m.body
	FROM turns t JOIN messages m ON m.turn_id=t.id WHERE t.id='turn'`).Scan(&mode, &disliked, &proposal, &body)
	if err != nil || mode.Valid || disliked || proposal || body != "旧回复" {
		t.Fatalf("unexpected migrated row: %+v %t %t %q: %v", mode, disliked, proposal, body, err)
	}
}

func TestPreferenceUpgradeFromVersionTwo(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	for _, module := range []Module{Accounts, Conversations} {
		conn, err := openPool(dir, module)
		if err != nil {
			t.Fatal(err)
		}
		if module == Conversations {
			owners, _ := schemas.ReadFile("owners.sql")
			if _, err = conn.ExecContext(ctx, string(owners)); err != nil {
				t.Fatal(err)
			}
		}
		for _, file := range []string{string(module) + ".sql", string(module) + "_v2.sql"} {
			schema, err := schemas.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = conn.ExecContext(ctx, string(schema)); err != nil {
				t.Fatal(err)
			}
		}
		insert := "INSERT INTO accounts(id,email,password_hash,created_at) VALUES('owner','owner@upgrade.test','hash',1)"
		if module == Conversations {
			insert = "INSERT INTO account_owners(id) VALUES('owner'); INSERT INTO conversations(id,account_id,title,kind,updated_at,pinned) VALUES('existing','owner','旧聊天','ordinary',123,1)"
		}
		if _, err = conn.ExecContext(ctx, insert+"; PRAGMA user_version=2;"); err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
	store, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var pinned, order, updated int64
	var group string
	if err = store.For(Conversations).QueryRowContext(ctx, "SELECT pinned,manual_order,updated_at,group_id FROM conversations WHERE id='existing'").Scan(&pinned, &order, &updated, &group); err != nil {
		t.Fatal(err)
	}
	if pinned != 1 || order != -123 || updated != 123 || group != "" {
		t.Fatal("migration changed existing conversation")
	}
	if _, err = store.For(Conversations).ExecContext(ctx, "INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES('new','owner','新聊天','ordinary',124)"); err != nil {
		t.Fatal(err)
	}
	if err = store.For(Conversations).QueryRowContext(ctx, "SELECT manual_order FROM conversations WHERE id='new'").Scan(&order); err != nil || order >= -123 {
		t.Fatalf("new conversation is not first: %d %v", order, err)
	}
}
