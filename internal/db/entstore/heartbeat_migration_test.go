package entstore

import (
	"slices"
	"testing"

	"clara/internal/db/ent/agenttickrun"
	"clara/internal/db/ent/conversation"
	"clara/internal/testutil/postgresfixture"
)

func TestInitializeDropsLegacyHeartbeatMemory(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkLegacyHeartbeatMemoryRemoval(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkLegacyHeartbeatMemoryRemoval(t, postgresfixture.DSN(t)) })
}

func checkLegacyHeartbeatMemoryRemoval(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	store, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Conversation.Create().SetID("chat").SetAccountID("owner").SetTitle("Personal Agent").
		SetKind(conversation.KindClara).SetUpdatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	const nextAt, summary = 42, "Prior heartbeat summary"
	resident, err := store.ResidentAgent.Create().SetAccountID("owner").SetConversationID("chat").SetTickNextAt(nextAt).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.AgentTickRun.Create().SetKey("old-heartbeat").SetAgentID(resident.ID).
		SetTrigger(agenttickrun.TriggerScheduled).SetState(agenttickrun.StateCommitted).
		SetScheduledAt(1).SetStartedAt(2).SetFinishedAt(3).SetOrganizationSummary(summary).Save(ctx)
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
		"ALTER TABLE resident_agents DROP COLUMN tick_last_finished_at",
		"ALTER TABLE resident_agents ADD COLUMN tick_memory TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE resident_agents ADD COLUMN tick_context_version BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE agent_tick_runs ADD COLUMN context_version BIGINT NOT NULL DEFAULT 0",
		"UPDATE resident_agents SET tick_memory = 'Retired notes', tick_context_version = 2",
		"UPDATE agent_tick_runs SET context_version = 2",
	} {
		if _, err := previous.ExecContext(ctx, statement); err != nil {
			t.Fatalf("prepare legacy heartbeat memory: %v", err)
		}
	}

	upgraded, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	currentAgent, err := upgraded.ResidentAgent.Get(ctx, resident.ID)
	if err != nil || currentAgent.TickNextAt != nextAt || currentAgent.TickLastFinishedAt != run.FinishedAt {
		t.Fatalf("personal Agent schedule after upgrade: %v, %v", currentAgent, err)
	}
	currentRun, err := upgraded.AgentTickRun.Get(ctx, run.ID)
	if err != nil || currentRun.State != agenttickrun.StateCommitted || currentRun.OrganizationSummary != summary {
		t.Fatalf("heartbeat history after upgrade: %v, %v", currentRun, err)
	}
	for _, table := range []struct {
		name    string
		retired []string
	}{
		{"resident_agents", []string{"tick_memory", "tick_context_version"}},
		{"agent_tick_runs", []string{"context_version"}},
	} {
		rows, err := previous.QueryContext(ctx, "SELECT * FROM "+table.name+" LIMIT 0")
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		_ = rows.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, column := range table.retired {
			if slices.Contains(columns, column) {
				t.Errorf("legacy column %s.%s still exists", table.name, column)
			}
		}
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
}
