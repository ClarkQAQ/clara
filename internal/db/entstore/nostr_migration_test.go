package entstore

import (
	"slices"
	"testing"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/migrate"
	"clara/internal/testutil/postgresfixture"
	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
)

func TestInitializeMigratesNostrAccounts(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkNostrAccountMigration(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkNostrAccountMigration(t, postgresfixture.DSN(t)) })
}

func checkNostrAccountMigration(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	backend, pool, err := connect(cfg.DataRoot, cfg.DatabaseURL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	previous := ent.NewClient(ent.Driver(sql.OpenDB(backend, pool)))
	tables, err := schema.CopyTables([]*schema.Table{migrate.AccountsTable, migrate.SessionsTable, migrate.APIKeysTable})
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range tables[:2] {
		table.Columns = slices.DeleteFunc(table.Columns, func(column *schema.Column) bool {
			if column.Name == "email" {
				column.Nullable = false
			}
			return column.Name == "nostr_pubkey"
		})
	}
	tables[0].Indexes = slices.DeleteFunc(tables[0].Indexes, func(index *schema.Index) bool {
		return index.Columns[0].Name == "nostr_pubkey"
	})
	if err := migrate.Create(ctx, previous.Schema, tables); err != nil {
		t.Fatal(err)
	}
	if err := previous.Account.Create().SetID("owner").SetEmail("owner@example.test").SetAdmin(true).SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(ctx, `INSERT INTO sessions (digest, account_id, expires_at) VALUES ('legacy-session', 'owner', 9223372036854775807)`); err != nil {
		t.Fatal(err)
	}
	if err := previous.APIKey.Create().SetID("legacy-key").SetLastFour("0000").SetAccountID("owner").SetCreatedAt(1).Exec(ctx); err != nil {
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
	owner, err := upgraded.Account.Get(ctx, "owner")
	if err != nil || owner.Email != "owner@example.test" || !owner.Admin || owner.NostrPubkey != "" || owner.PasswordHash != "fixture" {
		t.Fatalf("account after migration = %+v, %v", owner, err)
	}
	login, err := upgraded.SessionIdentity(ctx, "legacy-session")
	if err != nil || login.AccountID != owner.ID || login.NostrPubkey != "" {
		t.Fatalf("session after migration = %+v, %v", login, err)
	}
	if ownerID, err := upgraded.APIKeyAccount(ctx, "legacy-key"); err != nil || ownerID != owner.ID {
		t.Fatalf("API key after migration = %q, %v", ownerID, err)
	}
	for _, key := range []string{"key-one", "key-two"} {
		if err := upgraded.Account.Create().SetID(key).SetNostrPubkey(key).SetPasswordHash("").SetCreatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := upgraded.Account.Query().Where(account.EmailIsNil()).Count(ctx); err != nil || count != 2 {
		t.Fatalf("email-free accounts after migration = %d, %v", count, err)
	}
	if err := upgraded.Account.Create().SetID("third").SetNostrPubkey("key-one").SetPasswordHash("").SetCreatedAt(1).Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("duplicate public key accepted: %v", err)
	}
}
