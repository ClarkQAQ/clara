package entstore

import (
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/testutil/postgresfixture"
)

func TestStorageNodeMigration(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkStorageNodeMigration(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkStorageNodeMigration(t, postgresfixture.DSN(t)) })
}

func checkStorageNodeMigration(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	old, err := Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	var originalID int64
	if err := old.Write(ctx, func(tx *ent.Tx) error {
		if err := tx.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
			return err
		}
		for _, digest := range []string{"ordinary", "legacy-index"} {
			if err := tx.Blob.Create().SetID(digest).SetChecksum(1).SetSize(40).SetTouchedAt(1).Exec(ctx); err != nil {
				return err
			}
		}
		node, err := tx.File.Create().SetAccountID("owner").SetPath([]byte("/name.md")).SetDigest("ordinary").SetMode(0600).SetModifiedAt(1).Save(ctx)
		if err != nil {
			return err
		}
		originalID = node.ID
		return tx.SpecialFile.Create().SetAccountID("owner").SetKind("index").SetPath([]byte("/name.md")).
			SetDigest("legacy-index").SetMode(0640).SetModifiedAt(2).Exec(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	_, previous, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	_, indexErr := previous.ExecContext(ctx, "CREATE UNIQUE INDEX file_account_id_path_hash ON files(account_id, path_hash)")
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}
	if indexErr != nil {
		t.Fatal(indexErr)
	}
	for range 2 {
		func() {
			db, err := Initialize(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			nodes, err := db.File.Query().Where(file.AccountIDEQ("owner"), file.PathEQ([]byte("/name.md"))).
				Order(ent.Asc(file.FieldKind)).WithBlob().All(ctx)
			if err != nil || len(nodes) != 2 || nodes[0].ID != originalID || nodes[0].Edges.Blob.ID != "ordinary" ||
				nodes[1].Kind != "index" || nodes[1].Edges.Blob.ID != "legacy-index" || nodes[1].Mode != 0640 || nodes[1].SearchPath != "/name.md" {
				t.Fatalf("migrated nodes = %+v, %v", nodes, err)
			}
			if count, err := db.SpecialFile.Query().Count(ctx); err != nil || count != 0 {
				t.Fatalf("legacy nodes = %d, %v", count, err)
			}
		}()
	}
}
