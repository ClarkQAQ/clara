package entstore

import (
	"slices"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/migrate"
	"clara/internal/testutil/postgresfixture"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
)

func TestInitializeMigratesMessageFeedback(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkMessageFeedbackMigration(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkMessageFeedbackMigration(t, postgresfixture.DSN(t)) })
}

func checkMessageFeedbackMigration(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	backend, pool, err := connect(cfg.DataRoot, cfg.DatabaseURL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	driver := entsql.OpenDB(backend, pool)
	previous := ent.NewClient(ent.Driver(driver))
	tables, err := schema.CopyTables([]*schema.Table{migrate.AccountsTable, migrate.MessageFeedbackTable, migrate.MessageFeedbackSnapshotItemsTable})
	if err != nil {
		t.Fatal(err)
	}
	feedback := tables[1]
	feedback.Columns = slices.DeleteFunc(feedback.Columns, func(column *schema.Column) bool {
		if column.Name == "message_id" {
			column.Nullable = false
		}
		return column.Name == "turn_id" || column.Name == "execution_error"
	})
	feedback.Indexes = slices.DeleteFunc(feedback.Indexes, func(index *schema.Index) bool {
		return len(index.Columns) == 1 && index.Columns[0].Name == "turn_id"
	})
	feedback.Annotation.Checks = map[string]string{"feedback_range": "feedback IN (0, 1, 2)"}
	if err := migrate.Create(ctx, previous.Schema, tables); err != nil {
		t.Fatal(err)
	}
	if err := previous.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.ExecContext(ctx, "INSERT INTO message_feedback\n\t\t(id, account_id, conversation_id, conversation_title, message_id, feedback, created_at, updated_at)\n\t\tVALUES (1, 'owner', 'old-chat', '\u5df2\u6709\u5bf9\u8bdd', 'old-reply', 2, 1, 1)"); err != nil {
		t.Fatal(err)
	}
	if err := previous.MessageFeedbackSnapshotItem.Create().SetFeedbackID(1).SetPosition(1).SetTurnID("old-turn").
		SetCreatedAt(1).SetKind("message").SetBody([]byte("{\"id\":\"old-reply\",\"text\":\"\u5df2\u6709\u8bc4\u4ef7\u5feb\u7167\"}")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	legacy, err := upgraded.MessageFeedback.Get(ctx, 1)
	if err != nil || legacy.MessageID == nil || *legacy.MessageID != "old-reply" || legacy.TurnID != nil || legacy.Feedback != 2 {
		t.Fatalf("earlier feedback after migration: %+v, %v", legacy, err)
	}
	item, err := legacy.QueryMessageFeedbackSnapshotItems().Only(ctx)
	if err != nil || item.TurnID != "old-turn" || item.Position != 1 {
		t.Fatalf("earlier snapshot after migration: %+v, %v", item, err)
	}
	for sequence, turn := range []string{"failed-one", "failed-two"} {
		if err := upgraded.MessageFeedback.Create().SetID(int64(sequence + 2)).SetAccountID("owner").
			SetConversationID("old-chat").SetConversationTitle("").SetTurnID(turn).SetFeedback(3).
			SetExecutionError("\u6267\u884c\u5931\u8d25").SetCreatedAt(2).SetUpdatedAt(2).Exec(ctx); err != nil {
			t.Fatalf("write execution feedback after migration: %v", err)
		}
	}
}
