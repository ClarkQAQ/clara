package billing_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/billingsubscription"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/testutil/postgresfixture"
)

func TestDefaultPlanQuota(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { defaultPlanQuota(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { defaultPlanQuota(t, postgresfixture.DSN(t)) })
}

func defaultPlanQuota(t *testing.T, dsn string) {
	ctx := t.Context()
	svc, now := storefront(t, dsn)
	created := now.Add(-6 * time.Hour)
	if err := svc.DB.Account.UpdateOneID(accountID).SetCreatedAt(created.UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	catalog, err := svc.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Tiers[0].Offers[0].Duration = time.Hour
	catalog.Tiers[0].Rights.PersonalAgent = true
	setDefault := func(id string) {
		t.Helper()
		catalog.DefaultTierID = id
		catalog, err = svc.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog)
		if err != nil {
			t.Fatal(err)
		}
	}
	setDefault("pro")
	initial := overview(t, svc)
	reset := created.Add(10 * time.Hour)
	if initial.Subscription != nil || initial.DefaultPlan == nil || initial.DefaultPlan.TierID != "pro" ||
		!initial.DefaultPlan.Active || initial.DefaultPlan.EndsAt != 0 || !initial.Rights.PersonalAgent ||
		len(initial.Windows) != 2 || initial.Windows[0].ResetsAt != reset.UnixMilli() || initial.Windows[0].Remaining != "10" {
		t.Fatalf("initial default = %+v", initial)
	}
	if exists, err := svc.DB.BillingSubscription.Query().Exist(ctx); err != nil || exists {
		t.Fatalf("reading the default allocated a subscription: %v, %v", exists, err)
	}

	var wg sync.WaitGroup
	var ids [3]int64
	for i := range ids {
		wg.Go(func() {
			id, err := reserve(t, svc, *now)
			if err != nil {
				t.Error(err)
			}
			ids[i] = id
		})
	}
	wg.Wait()
	if sub, err := svc.DB.BillingSubscription.Query().Only(ctx); err != nil || !sub.IsDefault || sub.TierID != "pro" {
		t.Fatalf("concurrent first use = %v, %v", sub, err)
	}
	finish(t, svc, ids[0], "2")
	setDefault("plus")
	other, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, ids[1], "3")
	if current := overview(t, svc); current.Subscription != nil || current.DefaultPlan.TierID != "plus" ||
		current.Rights.PersonalAgent || current.Windows[0].Used != "0" {
		t.Fatalf("old charge leaked into replacement default: %+v", current)
	}
	setDefault("")
	finish(t, svc, other, "1")
	if current := overview(t, svc); current.Subscription != nil || current.DefaultPlan != nil || len(current.Windows) != 0 || !current.Rights.StorageDisabled {
		t.Fatalf("disabled default = %+v", current)
	}
	if _, err := reserve(t, svc, *now); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("cleared default admitted a request: %v", err)
	}
	catalog.Tiers[0].Windows[0].Amount = "12"
	catalog.Tiers[0].Windows[0].Period = 2 * time.Hour
	setDefault("pro")
	if window := overview(t, svc).Windows[0]; window.Remaining != "7" || window.ResetsAt != reset.UnixMilli() || window.NextPeriod != 2*time.Hour {
		t.Fatalf("restored usage after catalog edit = %+v", window)
	}
	if _, err := svc.Configure(ctx, accountID, billing.Options{Section: "renew", AutoRenew: true, OfferID: "period"}); !errors.Is(err, billing.ErrSubscription) {
		t.Fatalf("enabled auto-renewal on default: %v", err)
	}
	order := checkout(t, svc, billing.Purchase{TierID: "pro", OfferID: "period"}, "first")
	finish(t, svc, ids[2], "1")
	if current := overview(t, svc); order.Operation != "open" || current.DefaultPlan != nil || !current.Subscription.Active || current.Windows[0].Used != "0" {
		t.Fatalf("purchase of default tier = %+v, %+v", order, current)
	}
	paid, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	*now = time.UnixMilli(order.EndsAt)
	finish(t, svc, paid, "9")
	if current := overview(t, svc); current.Subscription.Active || current.DefaultPlan == nil || current.Windows[0].Used != "6" {
		t.Fatalf("fallback at exact expiration = %+v", current)
	}
	*now = reset
	if current := overview(t, svc); current.Windows[0].Used != "0" || current.Windows[0].ResetsAt != reset.Add(2*time.Hour).UnixMilli() || current.Windows[1].Used != "6" {
		t.Fatalf("default window rollover = %+v", current.Windows)
	}
	if count, err := svc.DB.BillingSubscription.Query().Where(billingsubscription.IsDefaultEQ(true)).Count(ctx); err != nil || count != 2 {
		t.Fatalf("default ledgers = %d, %v", count, err)
	}
}

func TestDefaultPlanBillingModes(t *testing.T) {
	ctx := t.Context()
	svc, catalog, now := newBillingFixture(t, "")
	tier := &catalog.Tiers[0]
	catalog.DefaultTierID = tier.ID
	tier.Windows = nil
	tier.Unlimited = true
	catalog, err := svc.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog)
	if err != nil {
		t.Fatal(err)
	}
	id, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	call, err := requestlog.New(svc.DB).StartNamedTool(ctx, svc, accountID, "mcp", "maps", "Maps", "sse", "20", 1, "Maps · route")
	if err != nil {
		t.Fatal(err)
	}
	if plan := overview(t, svc).DefaultPlan; !plan.Unlimited || plan.BalanceOnly {
		t.Fatalf("unlimited default = %+v", plan)
	}
	catalog.Tiers[0].Unlimited = false
	catalog.Tiers[0].BalanceOnly = true
	if _, err := svc.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	if err := call.Finish(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	if current := overview(t, svc); current.Balance != "0" {
		t.Fatalf("unlimited MCP call used balance: %v", current)
	}
	if charge := finish(t, svc, id, "100"); charge.QuotaAmount != "100" || charge.BalanceAmount != "0" {
		t.Fatalf("unlimited reservation = %+v", charge)
	}
	if _, err := reserve(t, svc, *now); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("balance-only default admitted a request: %v", err)
	}
	value := update(t, svc, billing.AccountUpdate{IdempotencyKey: "credit", BalanceDelta: "5"})
	if !value.DefaultPlan.BalanceOnly || value.DefaultPlan.Unlimited {
		t.Fatalf("balance-only default = %+v", value.DefaultPlan)
	}
	id, err = reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	if charge := finish(t, svc, id, "2"); charge.BalanceAmount != "2" || overview(t, svc).Balance != "3" {
		t.Fatalf("balance-only charge = %+v", charge)
	}
	if exists, err := svc.DB.BillingSubscription.Query().Exist(ctx); err != nil || exists {
		t.Fatalf("default without windows allocated a ledger: %v, %v", exists, err)
	}
}

func TestDefaultQuotaPerAccount(t *testing.T) {
	ctx := t.Context()
	svc, catalog, now := newBillingFixture(t, "")
	catalog.DefaultTierID = "pro"
	if _, err := svc.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	if err := svc.DB.Account.Create().SetID("other").SetEmail("other@billing.test").SetPasswordHash("").SetCreatedAt(now.UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, id, "10")
	if _, err := reserve(t, svc, *now); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("exhausted default admitted a request: %v", err)
	}
	call, err := requestlog.New(svc.DB).StartTool(ctx, svc, "other", "web_search", "test", "Test", "deepseek", "3", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := call.Finish(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	other, err := svc.Overview(ctx, "other")
	if err != nil || other.Windows[0].Used != "0.003" || overview(t, svc).Windows[0].Used != "10" {
		t.Fatalf("shared default leaked across accounts: %+v, %v", other, err)
	}
}
