package cloud

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"clara/internal/selected/containers/cloud/spec"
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
		if len(st.Nodes)+len(st.Containers)+len(st.Holds) != 0 {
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

func TestUpgradeContainerNodes(t *testing.T) {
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
		const legacy = `{
			"pools":{"default":{"id":"default"},"dev":{"id":"dev"},"empty":{"id":"empty"}},
			"nodes":{"a":{"id":"a","poolIds":["default"]},"c":{"id":"c","poolIds":["dev"]},
				"b":{"id":"b","poolIds":["dev","default"],"tokenHash":"unchanged"}},
			"containers":{
				"manual":{"source":"manual","nodeId":"a","targetNodeId":"b","bindingVersion":5,
					"policy":{"poolIds":["dev"],"autoMigrate":true},"applied":{"poolIds":["default"]}},
				"pending":{"source":"manual","policy":{"poolIds":["dev"]}},
				"pinned":{"source":"manual","policy":{"nodeId":"c","poolChange":"keep"}},
				"sub":{"source":"subscription","nodeId":"c","policy":{"poolIds":["dev","default"],"poolChange":"next_start"},
					"applied":{"poolIds":["default"]}}
			},
			"holds":{"purchase":[{"nodeId":"a","cpus":1}]},
			"jobs":{"move":{"action":"migrate","nodeId":"a","destination":"b"}}
		}`
		const tiers = `{"payment_revision":4,"tiers":[
			{"id":"pro","default_duration_ns":9007199254740993,"containers":{"count":2,"poolIds":["dev","default"],"placement":"priority","poolChange":"immediate"}},
			{"id":"unavailable","containers":{"count":1,"poolIds":["empty"]}},{"id":"none"}]}`
		if err := db.ContainerState.UpdateOneID(1).SetData([]byte(legacy)).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.BillingCatalog.Create().SetID(1).SetRevision(7).SetSettings([]byte(tiers)).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db = open()
			row, err := db.ContainerState.Get(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			catalog, err := db.BillingCatalog.Get(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			if row.Revision != 1 || catalog.Revision != 7 || bytes.Contains(row.Data, []byte(`"pool`)) || bytes.Contains(catalog.Settings, []byte(`"pool`)) {
				t.Fatal("migration repeated or left obsolete placement fields")
			}
			var state spec.State
			if err := json.Unmarshal(row.Data, &state); err != nil {
				t.Fatal(err)
			}
			m := state.Containers["manual"]
			if m.Policy.NodeID != "a" || m.Applied.NodeID != "a" || m.Policy.AutoMigrate || m.BindingVersion != 5 || m.TargetNodeID != "b" ||
				state.Jobs["move"].Destination != "b" || state.Holds["purchase"][0].NodeID != "a" || state.Nodes["b"].TokenHash != "unchanged" {
				t.Fatal("existing binding, migration, reservation or node changed")
			}
			sub := state.Containers["sub"]
			if !slices.Equal(sub.Policy.NodeIDs, []string{"b", "c", "a"}) || sub.Policy.NodeChange != "next_start" ||
				!slices.Equal(sub.Applied.NodeIDs, []string{"a", "b"}) || !slices.Equal(state.Containers["pending"].Policy.NodeIDs, []string{"b", "c"}) ||
				state.Containers["pinned"].Policy.NodeID != "c" {
				t.Fatal("placement lost candidates, priority or pinned node")
			}
			var settings struct {
				Payment int `json:"payment_revision"`
				Tiers   []struct {
					Duration   int64 `json:"default_duration_ns"`
					Containers spec.Policy
				}
			}
			if err := json.Unmarshal(catalog.Settings, &settings); err != nil {
				t.Fatal(err)
			}
			pro := settings.Tiers[0]
			if settings.Payment != 4 || pro.Duration != 9007199254740993 || !slices.Equal(pro.Containers.NodeIDs, sub.Policy.NodeIDs) ||
				pro.Containers.NodeChange != "immediate" || pro.Containers.Placement != "priority" || settings.Tiers[1].Containers.Count != 1 ||
				len(settings.Tiers[1].Containers.NodeIDs) != 0 || settings.Tiers[2].Containers.Count != 0 {
				t.Fatalf("unexpected catalog after migration: %+v", settings)
			}
		}
	}
	t.Run("SQLite", func(t *testing.T) { verify(t, Config{DataRoot: t.TempDir()}) })
	t.Run("PostgreSQL", func(t *testing.T) { verify(t, Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)}) })
}
