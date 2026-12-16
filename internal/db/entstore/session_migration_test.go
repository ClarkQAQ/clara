package entstore

import (
	"slices"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/testutil/postgresfixture"
)

func TestInitializeMigratesPermanentSessions(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkPermanentSessions(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkPermanentSessions(t, postgresfixture.DSN(t)) })
}

func checkPermanentSessions(t *testing.T, dsn string) {
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: dsn}
	store, err := Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	_, db, err := connect(cfg.DataRoot, dsn, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, query := range []string{
		"ALTER TABLE runtime_settings ADD COLUMN session_ttl_ns BIGINT NOT NULL",
		"ALTER TABLE sessions ADD COLUMN expires_at BIGINT NOT NULL",
		"CREATE INDEX sessions_expiry ON sessions (expires_at)",
		`INSERT INTO sessions (digest, account_id, signed_in_at, expires_at) VALUES
			('active', 'owner', 42, 9223372036854775807), ('expired', 'owner', 1, 2)`,
	} {
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 {
		upgraded, err := Initialize(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		active, err := upgraded.Session.Get(ctx, "active")
		if err != nil || active.AccountID != "owner" || active.SignedInAt != 42 {
			t.Fatalf("active session after upgrade = %v, %v", active, err)
		}
		if _, err := upgraded.SessionIdentity(ctx, "expired"); !ent.IsNotFound(err) {
			t.Fatalf("expired session after upgrade: %v", err)
		}
		if err := upgraded.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for table, retired := range map[string]string{"sessions": "expires_at", "runtime_settings": "session_ttl_ns"} {
		rows, err := db.QueryContext(ctx, "SELECT * FROM "+table+" LIMIT 0")
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		_ = rows.Close()
		if err != nil || slices.Contains(columns, retired) {
			t.Fatalf("%s columns after upgrade = %v, %v", table, columns, err)
		}
	}
}
