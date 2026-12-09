package entstore

import (
	"testing"

	"clara/internal/db/ent/storagegrant"
	"clara/internal/testutil/postgresfixture"
)

func TestInitializeRetiresOnlyPendingEmailInvitations(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkSharingMigration(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkSharingMigration(t, postgresfixture.DSN(t)) })
}

func checkSharingMigration(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	db, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, account := range []string{"owner", "accepted", "pending"} {
		check(db.Account.Create().SetID(account).SetEmail(account + "@example.test").SetPasswordHash("").SetCreatedAt(1).Exec(ctx))
	}
	check(db.StorageGrant.Create().SetNodeID(1).SetOwnerID("owner").SetAccountID("accepted").SetRole("editor").
		SetCreatedAt(1).SetJoinedAt(2).SetJoinedSequence(4).Exec(ctx))
	check(db.StorageGrant.Create().SetNodeID(1).SetOwnerID("owner").SetAccountID("pending").SetRole("viewer").SetCreatedAt(1).Exec(ctx))
	check(db.Close())

	upgraded, err := InitializeServer(ctx, cfg)
	check(err)
	t.Cleanup(func() { _ = upgraded.Close() })
	if count, err := upgraded.StorageGrant.Query().Where(storagegrant.AccountIDEQ("pending")).Count(ctx); err != nil || count != 0 {
		t.Fatalf("pending email grants = %d, %v", count, err)
	}
	accepted, err := upgraded.StorageGrant.Query().Only(ctx)
	if err != nil || accepted.AccountID != "accepted" || accepted.Role != "editor" || accepted.JoinedAt != 2 || accepted.JoinedSequence != 4 {
		t.Fatalf("accepted grant after upgrade = %+v, %v", accepted, err)
	}
}
