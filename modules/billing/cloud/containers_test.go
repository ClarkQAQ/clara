package billing_test

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/billing/cloud/payment"
	"clara/internal/selected/containers/cloud/control"
	"clara/internal/selected/containers/cloud/spec"
	"clara/internal/testutil/postgresfixture"
)

func configureContainers(t *testing.T, s billing.Service, fn func(*billing.Settings)) billing.Settings {
	t.Helper()
	settings, err := s.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fn(&settings)
	next, err := s.SaveCatalog(t.Context(), audit.Actor{}, settings.Revision, settings)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func containerState(t *testing.T, s billing.Service) spec.State {
	t.Helper()
	state, err := control.New(s.DB).Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func editContainers(t *testing.T, s billing.Service, fn func(*spec.State)) {
	t.Helper()
	if err := control.New(s.DB).Apply(t.Context(), func(state *spec.State) error { fn(state); return nil }); err != nil {
		t.Fatal(err)
	}
}

func containerFixture(t *testing.T, dsn string) (billing.Service, *time.Time) {
	t.Helper()
	s, now := storefront(t, dsn)
	editContainers(t, s, func(state *spec.State) {
		state.Nodes["host"] = &spec.Node{ID: "host", CPUs: 1, MemoryMiB: 512, DiskMiB: 2048, Online: true}
		state.Nodes["replacement"] = &spec.Node{ID: "replacement", CPUs: 1, MemoryMiB: 512, DiskMiB: 1024, Online: true}
		state.Settings.DefaultImageID = "img"
		state.Images["img"] = &spec.Image{ID: "img", Platform: "linux/arm64"}
	})
	configureContainers(t, s, func(settings *billing.Settings) {
		settings.Tiers[0].Containers = spec.Policy{Count: 1, CPUs: 1, MemoryMiB: 512, DiskMiB: 512, Admission: "strict", NodeIDs: []string{"host"}}
	})
	return s, now
}

func TestContainerAdmission(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { containerAdmission(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { containerAdmission(t, postgresfixture.DSN(t)) })
}

func containerAdmission(t *testing.T, dsn string) {
	ctx := t.Context()
	s, _ := containerFixture(t, dsn)
	owners := []string{accountID, "second"}
	if err := s.DB.Account.Create().SetID(owners[1]).SetEmail("second@example.com").SetPasswordHash("").SetCreatedAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	purchase := billing.Purchase{TierID: "pro", OfferID: "period"}
	var tokens [2]string
	for i, owner := range owners {
		_, token, err := s.Preview(ctx, owner, purchase)
		if err != nil {
			t.Fatal(err)
		}
		tokens[i] = token
	}
	if len(containerState(t, s).Holds) != 0 {
		t.Fatal("preview reserved capacity")
	}
	var wg sync.WaitGroup
	var orders [2]billing.Order
	var errs [2]error
	for i, owner := range owners {
		wg.Go(func() { orders[i], errs[i] = s.Place(ctx, owner, purchase, tokens[i], "first", payment.Debug) })
	}
	wg.Wait()
	winner := 0
	if errs[0] != nil {
		winner = 1
	}
	if errs[winner] != nil || !errors.Is(errs[1-winner], billing.ErrCapacity) {
		t.Fatalf("expected exactly one successful order: %v", errs)
	}
	o := orders[winner]
	again, err := s.Place(ctx, owners[winner], purchase, tokens[winner], "first", payment.Debug)
	if err != nil || again.Number != o.Number {
		t.Fatalf("duplicate order: %+v %v", again, err)
	}
	if _, err := s.ResolveDebug(ctx, o.AccountID, o.Number, payment.Processing); err != nil {
		t.Fatal(err)
	}
	state := containerState(t, s)
	if len(state.Holds) != 1 || len(state.Holds[o.Number]) != 1 || len(state.Containers) != 0 {
		t.Fatalf("processing payment lost hold: %+v", state)
	}
	if _, err := s.ResolveDebug(ctx, o.AccountID, o.Number, payment.Canceled); err != nil {
		t.Fatal(err)
	}
	if len(containerState(t, s).Holds) != 0 {
		t.Fatal("canceled order retained capacity")
	}
	bought := checkout(t, s, purchase, "second")
	first := containerState(t, s)
	if len(first.Containers) != 1 || len(first.Holds) != 0 {
		t.Fatalf("failed to consume hold: %+v", first)
	}
	var id string
	for _, c := range first.Containers {
		id = c.ID
		if c.ValidUntil != bought.EndsAt || c.NodeID != "host" || c.ImageID != "img" || c.Wait != "" {
			t.Fatalf("assignment: %+v", c)
		}
	}
	renewed := checkout(t, s, purchase, "renew")
	after := containerState(t, s)
	if len(after.Containers) != 1 || after.Containers[id] == nil || after.Containers[id].ValidUntil != renewed.EndsAt || renewed.EndsAt <= bought.EndsAt {
		t.Fatalf("renewal changed original binding: %+v", after)
	}
}

func TestContainerAdmissionRechecksPayment(t *testing.T) {
	s, now := containerFixture(t, "")
	ctx := t.Context()
	old := checkout(t, s, billing.Purchase{TierID: "basic", OfferID: "period"}, "old")
	*now = now.Add(time.Hour)
	p := billing.Purchase{TierID: "pro", OfferID: "period"}
	quote, token, err := s.Preview(ctx, accountID, p)
	if err != nil {
		t.Fatal(err)
	}
	order, err := s.Place(ctx, accountID, p, token, "change", payment.Debug)
	if err != nil {
		t.Fatal(err)
	}
	changed := configureContainers(t, s, func(settings *billing.Settings) {
		settings.Tiers[0].Containers.NodeIDs = []string{"replacement"}
		settings.Tiers[0].Containers.Placement = "priority"
	})
	if changed.PaymentRevision() != quote.Revision {
		t.Fatal("placement-only change invalidated the quote")
	}
	editContainers(t, s, func(st *spec.State) { st.Nodes["replacement"].Online = false })
	result, err := s.ResolveDebug(ctx, accountID, order.Number, payment.Succeeded)
	if err != nil || result.State != payment.Failed || result.RefundState != payment.Succeeded || result.Refund != quote.Due {
		t.Fatalf("failed admission did not refund: %+v %v", result, err)
	}
	repeated, err := s.ResolveDebug(ctx, accountID, order.Number, payment.Succeeded)
	if err != nil || repeated.Refund != result.Refund || len(repeated.Refunds) != 1 || repeated.RefundState != payment.Succeeded {
		t.Fatalf("duplicate refund: %+v %v", repeated, err)
	}
	active := overview(t, s).Subscription
	if active == nil || active.EndsAt != old.EndsAt || active.TierID != "basic" {
		t.Fatalf("failed switch replaced subscription: %+v", active)
	}
	if st := containerState(t, s); len(st.Holds) != 0 || len(st.Containers) != 0 {
		t.Fatalf("failed order leaked state: %+v", st)
	}
	next := configureContainers(t, s, func(settings *billing.Settings) { settings.Tiers[0].Containers.MemoryMiB++ })
	if next.PaymentRevision() == quote.Revision {
		t.Fatal("changed memory did not invalidate price terms")
	}
}

func TestContainerDefaultQueueAndStrictGrant(t *testing.T) {
	s, _ := containerFixture(t, "")
	ctx := t.Context()
	configureContainers(t, s, func(settings *billing.Settings) {
		settings.DefaultTierID = "pro"
		settings.Tiers[0].Containers.Count = 2
	})
	_, err := s.UpdateAccount(ctx, audit.Actor{}, accountID, billing.AccountUpdate{IdempotencyKey: "open", Operation: "open", TierID: "pro"})
	if !errors.Is(err, billing.ErrCapacity) || overview(t, s).Subscription != nil {
		t.Fatalf("strict admin grant not rolled back: %v", err)
	}
	code, err := s.CreateCode(ctx, audit.Actor{}, billing.Code{TierID: "pro", Duration: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	purchase := billing.Purchase{Code: code.Code}
	_, token, err := s.Preview(ctx, accountID, purchase)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Place(ctx, accountID, purchase, token, "redeem", ""); !errors.Is(err, billing.ErrCapacity) {
		t.Fatalf("strict redemption: %v", err)
	}
	if _, _, err := s.Preview(ctx, accountID, purchase); err != nil {
		t.Fatalf("rejected redemption consumed the code: %v", err)
	}
	ctl := control.New(s.DB)
	if err := ctl.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	st := containerState(t, s)
	var waiting, bound string
	for id, c := range st.Containers {
		if c.Wait == "capacity" {
			waiting = id
		} else if c.NodeID != "" {
			bound = id
		}
	}
	if len(st.Containers) != 2 || bound == "" || waiting == "" || overview(t, s).Containers.Count != 2 {
		t.Fatalf("default tier was treated as strict: %+v", st)
	}
	editContainers(t, s, func(st *spec.State) { st.Containers[bound].Status = "stopped" })
	if err := ctl.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	st = containerState(t, s)
	if len(st.Containers) != 2 || st.Containers[waiting].NodeID != "host" {
		t.Fatalf("queued slot not reused: %+v", st)
	}
	configureContainers(t, s, func(settings *billing.Settings) { settings.Tiers[0].Containers.Count = 1 })
	editContainers(t, s, func(st *spec.State) { st.Containers[waiting].Status = "stopped"; st.Containers[waiting].Priority = 9 })
	if err := ctl.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	st = containerState(t, s)
	if st.Containers[waiting].Grant != "active" || st.Containers[bound].Grant != "retained" {
		t.Fatal("downgrade did not respect retention priority")
	}
	configureContainers(t, s, func(settings *billing.Settings) { settings.Tiers[0].Containers.Count = 2 })
	if err := ctl.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	st = containerState(t, s)
	if len(st.Containers) != 2 || st.Containers[bound].Grant != "active" || st.Containers[bound].RetainUntil != 0 {
		t.Fatal("upgrade did not recover original container")
	}
}

func TestContainerCatalogReferences(t *testing.T) {
	s, _ := containerFixture(t, "")
	ctx := t.Context()
	settings := configureContainers(t, s, func(settings *billing.Settings) {
		settings.Tiers[0].Containers.ImageID = "img"
		settings.Tiers[0].Containers.NodeIDs = []string{"host", "replacement"}
	})
	if !settings.UsesContainerImage("img") || !settings.UsesContainerNode("host") || !settings.UsesContainerNode("replacement") || settings.UsesContainerNode("missing") {
		t.Fatal("missing tier references")
	}
	for _, field := range []string{"image", "unknown node", "duplicate node", "pinned node", "node change"} {
		invalid := settings.Clone()
		p := &invalid.Tiers[0].Containers
		switch field {
		case "image":
			p.ImageID = "missing"
		case "unknown node":
			p.NodeIDs[1] = "missing"
		case "duplicate node":
			p.NodeIDs[1] = "host"
		case "pinned node":
			p.NodeID = "host"
			p.NodeIDs = nil
		case "node change":
			p.NodeChange = "invalid"
		}
		if _, err := s.SaveCatalog(ctx, audit.Actor{}, settings.Revision, invalid); !errors.Is(err, billing.ErrInvalid) {
			t.Fatalf("accepted invalid %s reference: %v", field, err)
		}
	}
}

func TestContainerCatalogWithoutEligibleNodes(t *testing.T) {
	s, _ := containerFixture(t, "")
	ctx := t.Context()
	settings, err := s.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.DefaultTierID = "pro"
	settings.Tiers[0].Containers.NodeIDs = nil
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.BillingCatalog.Update().SetSettings(raw).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	ctl := control.New(s.DB)
	if err := ctl.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	st := containerState(t, s)
	if len(st.Containers) != 1 {
		t.Fatalf("missing queued grant: %+v", st.Containers)
	}
	var queued string
	for id, c := range st.Containers {
		if c.NodeID != "" || c.Wait != "capacity" {
			t.Fatalf("placement without eligible nodes: %+v", c)
		}
		queued = id
	}
	if _, err := s.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); !errors.Is(err, billing.ErrInvalid) {
		t.Fatalf("saved an empty node list: %v", err)
	}
	configureContainers(t, s, func(settings *billing.Settings) { settings.Tiers[0].Containers.NodeIDs = []string{"replacement"} })
	if err := ctl.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if restored := containerState(t, s).Containers[queued]; restored == nil || restored.NodeID != "replacement" {
		t.Fatalf("queued grant not restored on the configured node: %+v", restored)
	}
}

func TestContainerAdmissionRebooksAndDeduplicates(t *testing.T) {
	s, _ := containerFixture(t, "")
	ctx := t.Context()
	p := billing.Purchase{TierID: "pro", OfferID: "period"}
	_, token, err := s.Preview(ctx, accountID, p)
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.Place(ctx, accountID, p, token, "rebook", payment.Debug)
	if err != nil {
		t.Fatal(err)
	}
	editContainers(t, s, func(st *spec.State) { st.Nodes["host"].Online = false })
	configureContainers(t, s, func(settings *billing.Settings) {
		settings.Tiers[0].Containers.NodeIDs = []string{"host", "replacement"}
	})
	if o, err = s.ResolveDebug(ctx, accountID, o.Number, payment.Succeeded); err != nil || o.State != payment.Succeeded {
		t.Fatalf("capacity rebook: %+v %v", o, err)
	}
	editContainers(t, s, func(st *spec.State) { st.Nodes["replacement"].Online = false })
	if o, err = s.ResolveDebug(ctx, accountID, o.Number, payment.Succeeded); err != nil || o.RefundState != "" {
		t.Fatalf("duplicate confirmation: %+v %v", o, err)
	}
	st := containerState(t, s)
	if len(st.Holds) > 0 || len(st.Containers) != 1 {
		t.Fatalf("duplicate fulfillment %+v", st)
	}
	for _, c := range st.Containers {
		if c.NodeID != "replacement" {
			t.Fatal("stale hold was used")
		}
	}
}
