package cloud

import (
	"encoding/json"
	"errors"
	"testing"

	"clara/internal/container/spec"
	"clara/internal/testutil/postgresfixture"
)

func TestContainerStateUpgrade(t *testing.T) {
	verify := func(t *testing.T, cfg Config) {
		ctx := t.Context()
		open := func() *Store {
			db, err := Initialize(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			return db
		}
		db := open()
		if err := db.Account.Create().SetID("legacy").SetEmail("legacy@example.test").SetPasswordHash("").SetCreatedAt(0).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.BillingCatalog.Create().SetID(1).SetSettings([]byte(`{"tiers":[{"id":"legacy"}],"default_tier_id":"legacy"}`)).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		_, pool, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.ExecContext(ctx, "DROP TABLE container_state")
		if err = errors.Join(err, pool.Close()); err != nil {
			t.Fatal(err)
		}
		db = open()
		row, err := db.ContainerState.Query().Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		st := spec.NewState()
		if err := json.Unmarshal(row.Data, &st); err != nil {
			t.Fatal(err)
		}
		if len(st.Pools) != 1 || st.Pools["default"] == nil || len(st.Containers)+len(st.Holds) != 0 {
			t.Fatalf("unexpected legacy allocation %+v", st)
		}
		if _, err := db.Account.Get(ctx, "legacy"); err != nil {
			t.Fatal(err)
		}
		if n, err := db.BillingOrder.Query().Count(ctx); n != 0 || err != nil {
			t.Fatalf("unexpected orders %d: %v", n, err)
		}
		raw, err := db.BillingCatalog.Get(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		var catalog struct {
			Tiers []struct{ Containers spec.Policy }
		}
		if err := json.Unmarshal(raw.Settings, &catalog); err != nil || len(catalog.Tiers) != 1 || catalog.Tiers[0].Containers.Count != 0 {
			t.Fatal("legacy tier changed during upgrade")
		}
	}
	t.Run("SQLite", func(t *testing.T) { verify(t, Config{DataRoot: t.TempDir()}) })
	t.Run("PostgreSQL", func(t *testing.T) { verify(t, Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)}) })
}
