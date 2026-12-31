package control

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/billingorder"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/billing/cloud/payment"
	"clara/internal/selected/containers/cloud/spec"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
)

func fixture(t *testing.T, dsn string) (*Service, billing.Service) {
	t.Helper()
	db, err := store.Initialize(t.Context(), store.Config{DataRoot: t.TempDir(), DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db), billing.Service{DB: db, Currency: "CNY"}
}

func snapshot(t *testing.T, s *Service) spec.State {
	t.Helper()
	state, err := s.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func change(t *testing.T, s *Service, fn func(*spec.State)) {
	t.Helper()
	if err := s.Apply(t.Context(), func(state *spec.State) error { fn(state); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycle(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { lifecycle(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { lifecycle(t, postgresfixture.DSN(t)) })
}

func lifecycle(t *testing.T, dsn string) {
	ctx := t.Context()
	s, b := fixture(t, dsn)
	if err := s.db.Account.Create().SetID("user").SetEmail("owner@example.com").SetPasswordHash("").SetCreatedAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	change(t, s, func(st *spec.State) {
		st.Nodes["n"] = &spec.Node{ID: "n", Online: true, CPUs: 4, MemoryMiB: 1024, DiskMiB: 4096}
	})
	p := spec.Policy{NodeIDs: []string{"n"}, Count: 2, MemoryMiB: 128, DiskMiB: 256, CPUs: 1}
	p.Normalize()
	fallback := p.Clone()
	fallback.Count = 1
	_, err := b.SaveCatalog(ctx, audit.Actor{}, 0, billing.Settings{DefaultTierID: "basic", Tiers: []billing.Tier{
		{ID: "pro", Name: "Pro", DefaultDuration: time.Hour, Unlimited: true, Containers: p},
		{ID: "basic", Name: "Basic", DefaultDuration: time.Hour, Unlimited: true, Containers: fallback},
	}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(2000000000000)
	b.Now = func() time.Time { return now }
	change(t, s, func(st *spec.State) {
		if st.Settings.RetentionDays != 7 {
			t.Fatal("missing initial state")
		}
		st.Settings.DefaultImageID = "base"
		st.Images["base"] = &spec.Image{ID: "base"}
		for _, id := range []string{"manual", "permanent"} {
			st.Containers[id] = &spec.Container{ID: id, NodeID: "n", ImageID: "base", AccountID: "user", Source: "manual", Policy: p, Applied: p, Status: "stopped", Grant: "active", Desired: "stopped", ManualStop: true, RetentionDays: 1}
		}
		st.Containers["manual"].ValidUntil = now.Add(time.Hour).UnixMilli()
	})
	result, err := b.UpdateAccount(ctx, audit.Actor{}, "user", billing.AccountUpdate{IdempotencyKey: "open", Operation: "open", TierID: "pro"})
	if err != nil {
		t.Fatal(err)
	}
	end := result.Subscription.EndsAt
	var kept, retained string
	change(t, s, func(st *spec.State) {
		for _, c := range st.Containers {
			if c.Source == "subscription" {
				c.Status = "stopped"
				if kept == "" {
					kept = c.ID
					c.Priority = 1
				} else {
					retained = c.ID
				}
			}
		}
	})
	check := func(at int64) spec.State {
		t.Helper()
		if err := s.reconcile(ctx, at); err != nil {
			t.Fatal(err)
		}
		return snapshot(t, s)
	}
	if st := check(end - 1); len(st.Containers) != 4 || st.Containers[kept].TierID != "pro" || st.Containers["manual"].Grant != "active" {
		t.Fatal("early expiration")
	}
	st := check(end)
	if st.Containers[kept].TierID != "basic" || st.Containers[kept].ValidUntil != 0 || st.Containers[retained].Grant != "retained" || st.Containers["manual"].Grant != "retained" || st.Containers["permanent"].Grant != "active" {
		t.Fatal("incorrect expiration or fallback")
	}
	change(t, s, func(st *spec.State) { st.Containers["manual"].ValidUntil = 0 })
	st = check(end + 1)
	if c := st.Containers["manual"]; c.Grant != "active" || c.StopReason != "manual" || c.Desired != "stopped" {
		t.Fatalf("manual extension: %+v", c)
	}
	deadline := st.Containers[retained].RetainUntil
	if deadline != end+7*86400000 {
		t.Fatal("retention starts at expiration, not reconciliation")
	}
	change(t, s, func(st *spec.State) { st.Nodes["n"].Online = false })
	if check(deadline).Containers[retained].Grant != "retained" {
		t.Fatal("disconnected node was cleaned")
	}
	if err := s.db.BillingOrder.Create().SetAccountID("user").SetNumber("renewal").SetIdempotencyKey("key").SetKind("subscription").SetState(payment.Processing).SetCreatedAt(end - 1).SetExpiresAt(end).SetSnapshot([]byte("{}")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	change(t, s, func(st *spec.State) { st.Nodes["n"].Online = true })
	if check(deadline + 1).Containers[retained].Grant != "retained" {
		t.Fatal("unknown payment allowed data deletion")
	}
	if err := s.db.BillingOrder.Update().Where(billingorder.NumberEQ("renewal")).SetState(payment.Canceled).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if check(deadline + 2).Containers[retained].Grant != "deleting" {
		t.Fatal("confirmed cancellation did not unblock cleanup")
	}
	now = time.UnixMilli(deadline + 3)
	if _, err := b.UpdateAccount(ctx, audit.Actor{}, "user", billing.AccountUpdate{IdempotencyKey: "reopen", Operation: "open", TierID: "pro"}); err != nil {
		t.Fatal(err)
	}
	if st := check(deadline + 4); len(st.Containers) != 5 || st.Containers[retained].Grant != "deleting" {
		t.Fatal("reactivation reused a deleting instance")
	}
}

func TestDefaultTierAcrossPages(t *testing.T) {
	s, b := fixture(t, "")
	ctx := t.Context()
	var accounts []*ent.AccountCreate
	for i := 0; i < pageSize+1; i++ {
		id := fmt.Sprintf("user%03d", i)
		accounts = append(accounts, s.db.Account.Create().SetID(id).SetEmail(id+"@example.com").SetPasswordHash("").SetCreatedAt(0))
	}
	if err := s.db.Account.CreateBulk(accounts...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	change(t, s, func(st *spec.State) { st.Nodes["n"] = &spec.Node{ID: "n"} })
	if _, err := b.SaveCatalog(ctx, audit.Actor{}, 0, billing.Settings{DefaultTierID: "free", Tiers: []billing.Tier{{ID: "free", Name: "Free", DefaultDuration: time.Hour, Unlimited: true, Containers: spec.Policy{NodeIDs: []string{"n"}, Count: 1, CPUs: 1, MemoryMiB: 1, DiskMiB: 1}}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	st := snapshot(t, s)
	if len(st.Containers) != len(accounts) {
		t.Fatal("incomplete default tier coverage")
	}
	before, err := s.db.ContainerState.Get(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := New(s.db).Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := s.db.ContainerState.Get(ctx, 1)
	if err != nil || before.Revision != after.Revision {
		t.Fatalf("restart repeated allocation: %v", err)
	}
	if err := s.db.Account.Create().SetID("new").SetEmail("new@example.test").SetPasswordHash("").SetCreatedAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if len(snapshot(t, s).Containers) != len(accounts)+1 {
		t.Fatal("new account did not receive default quota")
	}
}

func TestParallelUpdates(t *testing.T) {
	run := func(t *testing.T, dsn string) {
		s, _ := fixture(t, dsn)
		ctx := t.Context()
		const workers = 10
		wg := sync.WaitGroup{}
		for range workers {
			wg.Go(func() {
				if err := s.Apply(ctx, func(st *spec.State) error { st.Settings.ExportHours++; return nil }); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		failed := errors.New("rollback")
		if err := s.Apply(ctx, func(st *spec.State) error { st.Settings.ExportHours = 0; return failed }); !errors.Is(err, failed) {
			t.Fatal(err)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := s.Apply(canceled, func(*spec.State) error { t.Fatal("executed canceled mutation"); return nil }); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if snapshot(t, s).Settings.ExportHours != 24+workers {
			t.Fatal("concurrent mutation lost")
		}
	}
	t.Run("SQLite", func(t *testing.T) { run(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { run(t, postgresfixture.DSN(t)) })
}
