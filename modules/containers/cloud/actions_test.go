package container

import (
	"errors"
	"testing"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/containers/cloud/control"
	"clara/internal/selected/containers/cloud/spec"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
)

func TestRemoveNodeReferencedByTier(t *testing.T) {
	verify := func(t *testing.T, dsn string) {
		ctx := t.Context()
		db, err := store.Initialize(ctx, store.Config{DataRoot: t.TempDir(), DatabaseURL: dsn})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		s := Service{db: db, ctl: control.New(db)}
		value, err := s.Action(ctx, "", true, "node", "", `{"name":"standby"}`)
		if err != nil {
			t.Fatal(err)
		}
		id := value.(map[string]string)["id"]
		b := billing.Service{DB: db}
		tier := billing.Tier{ID: "pro", Name: "Pro", NoExpiration: true, Unlimited: true,
			Containers: spec.Policy{Count: 1, CPUs: 1, MemoryMiB: 256, DiskMiB: 512, NodeIDs: []string{id}}}
		catalog, err := b.SaveCatalog(ctx, audit.Actor{}, 0, billing.Settings{Tiers: []billing.Tier{tier}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Action(ctx, "", true, "removeNode", id, ""); !errors.Is(err, busy) {
			t.Fatalf("removed a node still selected by an unused tier: %v", err)
		}
		catalog.Tiers[0].Containers.Count = 0
		if _, err := b.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Action(ctx, "", true, "removeNode", id, ""); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("SQLite", func(t *testing.T) { verify(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verify(t, postgresfixture.DSN(t)) })
}
