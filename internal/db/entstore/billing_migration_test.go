package entstore

import (
	"encoding/json"
	"slices"
	"testing"

	"clara/internal/testutil/postgresfixture"
)

func TestMigrateBillingCatalog(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkBillingMigration(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkBillingMigration(t, postgresfixture.DSN(t)) })
}

func checkBillingMigration(t *testing.T, dsn string) {
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: dsn}
	store, err := Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RuntimeSetting.Create().SetID(1).SetRegistration(true).SetRevision(5).
		SetMaxConcurrentTurns(6).SetQuotaConcurrentTurns(3).SetMaxFileBytes(100).SetTrashRetentionNs(123456789).
		SetSpeechVoices([]byte("[]")).SetSpeechDefaultVoice("").SetSpeechInstruction("Natural").SetSpeechCfgScale(1).SetSpeechSeed(42).
		SetSpeechRequestTimeoutNs(123456789).SetSpeechMaxAudioBytes(100).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Account.Create().SetID("payer").SetEmail("payer@example.test").SetPasswordHash("").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.BillingOrder.Create().SetNumber("legacy").SetAccountID("payer").SetIdempotencyKey("original").
		SetKind("recharge").SetState("succeeded").SetCreatedAt(1).SetExpiresAt(2).
		SetSnapshot(json.RawMessage(`{"Number":"legacy","Provider":"debug"}`)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	_, legacy, err := connect(cfg.DataRoot, dsn, false)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	for _, query := range []string{
		"DROP TABLE payment_applications",
		"DROP INDEX billingorder_payment_open_id",
		"ALTER TABLE billing_orders DROP COLUMN payment_open",
		"DROP TABLE billing_catalog",
		"ALTER TABLE runtime_settings ADD COLUMN billing JSON",
		"ALTER TABLE runtime_settings ADD COLUMN quota_tokens_per_month BIGINT NOT NULL DEFAULT 987",
		"ALTER TABLE runtime_settings ADD COLUMN quota_storage_bytes BIGINT NOT NULL DEFAULT 321",
		"ALTER TABLE runtime_settings ADD COLUMN search_enabled BOOLEAN NOT NULL DEFAULT FALSE",
		"ALTER TABLE runtime_settings ADD COLUMN speech_enabled BOOLEAN NOT NULL DEFAULT TRUE",
		"ALTER TABLE runtime_settings ADD COLUMN document_enabled BOOLEAN NOT NULL DEFAULT FALSE",
		`UPDATE runtime_settings SET billing = '{"tiers":[{"id":"pro","name":"Pro","default_duration_ns":31536000000000000,"unlimited":true}],"default_tier_id":"pro"}'`,
	} {
		if _, err := legacy.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		upgraded, err := Initialize(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		order, err := upgraded.BillingOrder.Query().Only(ctx)
		if err != nil || order.PaymentOpen || order.Number != "legacy" || order.State != "succeeded" {
			t.Fatalf("legacy order %v %v", order, err)
		}
		if count, err := upgraded.PaymentApplication.Query().Count(ctx); err != nil || count != 0 {
			t.Fatalf("payment applications %d %v", count, err)
		}
		row, err := upgraded.BillingCatalog.Get(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		var value struct {
			Base    json.RawMessage `json:"base"`
			Default string          `json:"default_tier_id"`
			Tiers   []struct {
				ID       string `json:"id"`
				Duration int64  `json:"default_duration_ns"`
				Inherit  bool   `json:"inherit_storage"`
				Rights   struct {
					Personal bool  `json:"personal_agent"`
					Storage  int64 `json:"storage_bytes"`
				} `json:"rights"`
			} `json:"tiers"`
		}
		if err := json.Unmarshal(row.Settings, &value); err != nil || value.Base != nil || value.Default != "" || len(value.Tiers) != 1 || value.Tiers[0].ID != "pro" || value.Tiers[0].Duration != 31536000000000000 || value.Tiers[0].Inherit || value.Tiers[0].Rights.Storage != 321 || !value.Tiers[0].Rights.Personal {
			t.Fatalf("billing catalog after migration = %s, %v", row.Settings, err)
		}
		if settings, err := upgraded.RuntimeSetting.Get(ctx, 1); err != nil || settings.Revision != 5 || settings.MaxConcurrentTurns != 6 {
			t.Fatalf("runtime settings after migration = %v, %v", settings, err)
		}
		if err := upgraded.Close(); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := legacy.QueryContext(ctx, "SELECT * FROM runtime_settings LIMIT 0")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"quota_tokens_per_month", "quota_storage_bytes", "billing", "search_enabled", "speech_enabled", "document_enabled"} {
		if slices.Contains(columns, name) {
			t.Errorf("retained runtime_settings.%s", name)
		}
	}
}
