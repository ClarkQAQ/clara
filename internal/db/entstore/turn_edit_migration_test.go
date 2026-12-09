package entstore

import (
	"testing"

	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/submission"
	"clara/internal/testutil/postgresfixture"
)

func TestInitializeMigratesTurnEdits(t *testing.T) {
	for _, backend := range []string{"SQLite", "PostgreSQL"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			cfg := Config{DataRoot: t.TempDir()}
			if backend == "PostgreSQL" {
				cfg.DatabaseURL = postgresfixture.DSN(t)
			}
			store, err := Initialize(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if err := store.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := store.Conversation.Create().SetID("chat").SetAccountID("owner").SetTitle("Existing chat").
				SetKind(conversation.KindOrdinary).SetUpdatedAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			old, err := store.Submission.Create().SetKey("old-message").SetConversationID("chat").SetBody("Existing queued message").
				SetMode(submission.ModeQueue).SetStatus(submission.StatusQueued).SetCreatedAt(1).Save(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			_, previous, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
			if err != nil {
				t.Fatal(err)
			}
			defer previous.Close()
			for _, statement := range []string{
				"DROP INDEX submissions_status_sequence",
				"ALTER TABLE submissions DROP COLUMN edit_source_turn_id",
				"ALTER TABLE submissions DROP COLUMN edit_result_turn_id",
			} {
				if _, err := previous.ExecContext(ctx, statement); err != nil {
					t.Fatalf("prepare previous schema: %v", err)
				}
			}
			if err := previous.Close(); err != nil {
				t.Fatal(err)
			}
			upgraded, err := Initialize(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer upgraded.Close()
			item, err := upgraded.Submission.Get(ctx, old.ID)
			if err != nil || item.Body != old.Body || item.Status != submission.StatusQueued || item.EditSourceTurnID != "" || item.EditResultTurnID != "" {
				t.Fatalf("queued message after upgrade: %v, %v", item, err)
			}
			if err := upgraded.Submission.Create().SetKey("edit").SetConversationID("chat").SetBody("Replacement text").
				SetMode(submission.ModeSteer).SetStatus(submission.StatusPendingEdit).SetEditSourceTurnID("original-turn").SetCreatedAt(2).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}
