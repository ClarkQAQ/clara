package auth

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/db/entstore"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func TestAccountSecurityMigration(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		root := t.TempDir()
		verifyAccountSecurityMigration(t, entstore.Config{DataRoot: root}, "sqlite", filepath.Join(root, entstore.SQLiteFilename))
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := postgresfixture.DSN(t)
		verifyAccountSecurityMigration(t, entstore.Config{DataRoot: t.TempDir(), DatabaseURL: dsn}, "pgx", dsn)
	})
}

func verifyAccountSecurityMigration(t *testing.T, cfg entstore.Config, driver, dsn string) {
	t.Helper()
	ctx := t.Context()
	store, err := entstore.Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	auth := Service{DB: store, Config: config.Env{Registration: true, SessionTTL: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}}
	const (
		email    = "legacy@example.test"
		password = "test account password"
		issuer   = "https://issuer.example.test"
	)
	owner, err := auth.Register(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.OIDCIdentity.Create().SetAccountID(owner.ID).SetIssuer(issuer).SetSubject("legacy-identity").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	token, err := auth.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	legacy, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	for _, change := range []string{
		"DROP TABLE passkeys",
		"DROP TABLE email_changes",
		"DROP TABLE email_change_notices",
		"ALTER TABLE sessions DROP COLUMN security_verified_at",
	} {
		if _, err := legacy.ExecContext(ctx, change); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := entstore.Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = migrated.Close() })
	auth.DB = migrated
	state, err := auth.SecurityState(ctx, "Bearer "+token)
	if err != nil || state.AccountID != owner.ID || state.RecentlyVerified || !state.HasPassword || !state.AllowChanges {
		t.Fatalf("existing session after migration: %+v, %v", state, err)
	}
	if value, err := auth.Login(ctx, email, password); err != nil || value.ID != owner.ID {
		t.Fatalf("existing password after migration: %v", err)
	}
	if id, _, err := auth.oidcLogin(ctx, issuer, oidcClaims{Subject: "legacy-identity"}, ""); err != nil || id != owner.ID {
		t.Fatalf("existing OIDC identity after migration: %v", err)
	}
	if count, err := migrated.Passkey.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("new credentials after migration: %d, %v", count, err)
	}
}
