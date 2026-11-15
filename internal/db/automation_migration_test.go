package db

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"testing"

	"clara-cloud/internal/db/query"
)

func TestAutomationUpgradePreservesPendingCronDelivery(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	legacy := openAutomationMigrationFixture(t, root, 23)
	_, err := legacy.ExecContext(ctx, `
INSERT INTO account_owners VALUES('one');
INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES('clara','one','Clara','clara',1);
INSERT INTO automations(id,account_id,title,expression,prompt,next_at,enabled)
VALUES('old-cron','one','Cron','0 9 * * *','configured prompt',200,1);
INSERT INTO automation_runs(id,automation_id,account_id,prompt,scheduled_at,delivered)
VALUES('scheduled_old','old-cron','one','accepted prompt',100,0);
INSERT INTO resident_events(id,agent_id,run_id,kind,body,created_at)
VALUES('clara:automation:scheduled_old','clara','','automation','accepted prompt',100);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	q := store.For(Conversations).Q
	rules, err := q.AgentAutomations(ctx, "one")
	if err != nil || len(rules) != 1 || rules[0].Kind != "cron" || rules[0].Expression != "0 9 * * *" || rules[0].NextAt != 200 || rules[0].Enabled != 1 {
		t.Fatalf("migrated rules: %+v, %v", rules, err)
	}
	pending, err := q.UndeliveredAgentAutomationRun(ctx, "scheduled_old")
	if err != nil || pending.Prompt != "accepted prompt" || pending.AccountID != "one" {
		t.Fatalf("pending run: %+v, %v", pending, err)
	}
	event, err := q.AgentResidentEvent(ctx, "clara:automation:scheduled_old")
	if err != nil || event.Body != pending.Prompt {
		t.Fatalf("previously enqueued event: %+v, %v", event, err)
	}
}

func TestAutomationMessageUpgradeBackfillsTopic(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	legacy := openAutomationMigrationFixture(t, root, 24)
	_, err := legacy.ExecContext(ctx, `
INSERT INTO account_owners VALUES('one');
INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES('clara','one','Clara','clara',1);
INSERT INTO automations(id,account_id,kind,title,expression,prompt,next_at,enabled)
VALUES('old-inbox','one','inbox','Inbox','','configured prompt',0,1);
INSERT INTO automation_runs(id,automation_id,account_id,prompt,scheduled_at,delivered)
VALUES('inbox-event','old-inbox','one','accepted prompt',100,1),
      ('non-string','old-inbox','one','pending prompt',200,0),
      ('invalid-json','old-inbox','one','other prompt',300,0);
INSERT INTO automation_messages(id,automation_id,source_key,sender,subject,body,body_status,raw_json)
VALUES('inbox-event','old-inbox','http:receipt','CI','subject','body','','{"topic":"构建","from":"CI"}'),
      ('non-string','old-inbox','http:number','CI','number','body','','{"topic":123}'),
      ('invalid-json','old-inbox','http:invalid','CI','invalid','body','','legacy invalid data');
INSERT INTO resident_events(id,agent_id,run_id,kind,body,delivered,created_at)
VALUES('clara:automation:inbox-event','clara','','automation','accepted prompt',1,101);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c := store.For(Conversations)
	var topic, sender, body, raw string
	var readAt, deletedAt, delivered int64
	err = c.QueryRowContext(ctx, `SELECT m.topic,m.sender,m.body,m.raw_json,m.read_at,m.deleted_at,r.delivered
FROM automation_messages m JOIN automation_runs r ON r.id=m.id WHERE m.id='inbox-event'`).Scan(
		&topic, &sender, &body, &raw, &readAt, &deletedAt, &delivered)
	if err != nil || topic != "构建" || sender != "CI" || body != "body" || raw != `{"topic":"构建","from":"CI"}` || readAt != 0 || deletedAt != 0 || delivered != 1 {
		t.Fatalf("migrated message: %q %q %q %q %d %d %d %v", topic, sender, body, raw, readAt, deletedAt, delivered, err)
	}
	messages, err := c.Q.ListAutomationMessages(ctx, query.ListAutomationMessagesParams{
		AccountID: "one", AutomationID: "old-inbox", Before: 0, PageLimit: 3,
	})
	if err != nil || len(messages) != 3 || messages[2].ID != "inbox-event" || messages[2].ReadByClara != 1 {
		t.Fatalf("historical Clara receipt: %+v, %v", messages, err)
	}
	var blankTopics int
	if err := c.QueryRowContext(ctx, "SELECT count(*) FROM automation_messages WHERE id IN ('non-string','invalid-json') AND topic=''").Scan(&blankTopics); err != nil || blankTopics != 2 {
		t.Fatalf("non-string and invalid JSON topics: %d %v", blankTopics, err)
	}
}

func TestAutomationInboxUpgradeKeepsLegacyDigest(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	legacy := openAutomationMigrationFixture(t, root, 25)
	if _, err := legacy.ExecContext(ctx, "INSERT INTO account_owners VALUES('one')"); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("legacy inbox credential"))
	_, err := legacy.ExecContext(ctx, `INSERT INTO automations(id,account_id,kind,title,expression,prompt,next_at,enabled,inbox_token_hash)
VALUES('old-inbox','one','inbox','Inbox','','configured prompt',0,1,?)`, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	q := store.For(Conversations).Q
	row, err := q.AutomationInboxCredential(ctx, query.AutomationInboxCredentialParams{ID: "old-inbox", AccountID: "one"})
	if err != nil || !bytes.Equal(row.InboxTokenHash, digest[:]) || len(row.InboxTokenCiphertext) != 0 {
		t.Fatalf("legacy inbox credential after migration: digest kept=%v, ciphertext absent=%v, error=%v", bytes.Equal(row.InboxTokenHash, digest[:]), len(row.InboxTokenCiphertext) == 0, err)
	}
}

func openAutomationMigrationFixture(t *testing.T, root string, version int) *sql.DB {
	t.Helper()
	ctx := t.Context()
	legacy, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = legacy.Close() })
	names := []string{"owners.sql", "conversations.sql"}
	for v := 2; v <= version; v++ {
		names = append(names, fmt.Sprintf("conversations_v%d.sql", v))
	}
	for _, name := range names {
		raw, err := schemas.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.ExecContext(ctx, string(raw)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := legacy.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", version)); err != nil {
		t.Fatal(err)
	}
	return legacy
}
