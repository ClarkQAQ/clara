package calendar

import (
	"database/sql"
	"path/filepath"
	"testing"

	"clara-cloud/ent/accountpreference"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil/postgresfixture"
)

func TestCalendarSchemaUpgrade(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		cfg := entstore.Config{DataRoot: t.TempDir()}
		checkCalendarSchemaUpgrade(t, cfg, "sqlite", filepath.Join(cfg.DataRoot, entstore.SQLiteFilename))
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := entstore.Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)}
		checkCalendarSchemaUpgrade(t, cfg, "pgx", cfg.DatabaseURL)
	})
}

func checkCalendarSchemaUpgrade(t *testing.T, cfg entstore.Config, driver, dsn string) {
	t.Helper()
	ctx := t.Context()
	const account = "legacy"
	store, err := entstore.Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	addAccount(t, New(store), account)
	if err := store.AccountPreference.Create().SetAccountID(account).SetDeleteConversationFiles(true).
		SetAppearanceVersion(8).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = legacy.Close() })
	for _, statement := range []string{
		"DROP TABLE calendar_operations", "DROP TABLE calendar_entries",
		"ALTER TABLE account_preferences DROP COLUMN calendar_timezone",
		"ALTER TABLE account_preferences DROP COLUMN calendar_show_lunar",
		"ALTER TABLE account_preferences DROP COLUMN calendar_version",
	} {
		if _, err := legacy.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := entstore.Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = upgraded.Close() })
	pref, err := upgraded.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).Only(ctx)
	if err != nil || pref.AppearanceVersion != 8 || !pref.DeleteConversationFiles {
		t.Fatalf("existing preferences = %+v, %v", pref, err)
	}
	svc := New(upgraded)
	settings, err := svc.GetSettings(ctx, account)
	if err != nil || settings.Timezone != defaultTimezone || settings.ShowLunar || settings.Version != 0 {
		t.Fatalf("upgraded settings = %+v, %v", settings, err)
	}
	if _, err := svc.UpdateSettings(ctx, account, 0, "UTC", true); err != nil {
		t.Fatal(err)
	}
	created := create(t, svc, account, "after-upgrade", EntryData{Kind: KindTask, Title: "\u9a8c\u8bc1\u8fc1\u79fb"})
	if receipt, err := svc.RecoverMutation(ctx, account, "after-upgrade"); receipt != created || err != nil {
		t.Fatalf("upgraded calendar receipt = %+v, %v", receipt, err)
	}
}
