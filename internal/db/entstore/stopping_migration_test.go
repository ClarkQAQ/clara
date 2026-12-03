package entstore

import (
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/contextoperation"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/run"
	"clara/internal/testutil/postgresfixture"
)

func TestInitializeMigratesStoppingIndexes(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkStoppingIndexes(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkStoppingIndexes(t, postgresfixture.DSN(t)) })
}

func checkStoppingIndexes(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	store, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"turn-chat", "context-chat"} {
		if err := store.Conversation.Create().SetID(id).SetAccountID("owner").SetKind(conversation.KindOrdinary).
			SetTitle(id).SetUpdatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Run.Create().SetID("first-turn").SetConversationID("turn-chat").SetSequence(1).
		SetKind(run.KindOrdinary).SetState(run.StateRunning).SetStartedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	previous, err := store.ContextOperation.Create().SetKey("first-operation").SetConversationID("context-chat").
		SetAction(contextoperation.ActionCompress).SetState(contextoperation.StateRunning).SetStartedAt(1).SetAfterMessageSequence(0).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	_, oldDB, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	defer oldDB.Close()
	for _, statement := range []string{
		"DROP INDEX active_run",
		"CREATE UNIQUE INDEX active_run ON runs (conversation_id) WHERE state IN ('queued', 'running')",
		"DROP INDEX context_operations_manual_active",
		"CREATE UNIQUE INDEX context_operations_manual_active ON context_operations (conversation_id) WHERE state = 'running' AND turn_id = ''",
		"DROP INDEX context_operations_active",
		"CREATE INDEX context_operations_active ON context_operations (conversation_id, turn_id) WHERE state = 'running'",
	} {
		if _, err := oldDB.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := oldDB.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	if err := upgraded.Run.UpdateOneID("first-turn").SetState(run.StateStopping).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	createTurn := func() error {
		return upgraded.Run.Create().SetID("second-turn").SetConversationID("turn-chat").SetSequence(2).
			SetKind(run.KindOrdinary).SetState(run.StateQueued).SetStartedAt(2).Exec(ctx)
	}
	if err := createTurn(); !ent.IsConstraintError(err) {
		t.Fatalf("queued turn was not excluded during stopping: %v", err)
	}
	if err := upgraded.Run.UpdateOneID("first-turn").SetState(run.StateStopped).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := createTurn(); err != nil {
		t.Fatal(err)
	}

	if err := upgraded.ContextOperation.UpdateOneID(previous.ID).SetState(contextoperation.StateStopping).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	createOperation := func() error {
		return upgraded.ContextOperation.Create().SetKey("second-operation").SetConversationID("context-chat").
			SetAction(contextoperation.ActionFold).SetState(contextoperation.StateRunning).SetStartedAt(2).SetAfterMessageSequence(0).Exec(ctx)
	}
	if err := createOperation(); !ent.IsConstraintError(err) {
		t.Fatalf("manual operation was not excluded during stopping: %v", err)
	}
	if err := upgraded.ContextOperation.UpdateOneID(previous.ID).SetState(contextoperation.StateStopped).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := createOperation(); err != nil {
		t.Fatal(err)
	}
}
