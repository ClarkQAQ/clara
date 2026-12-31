package billing_test

import (
	"fmt"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/testutil/postgresfixture"
)

func configureAutomatic(t *testing.T, s billing.Service, options billing.Options) *ent.BillingPreference {
	t.Helper()
	pref, err := s.Configure(t.Context(), accountID, options)
	if err != nil {
		t.Fatal(err)
	}
	return pref
}

func reconcile(t *testing.T, s billing.Service) {
	t.Helper()
	if err := s.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func inFlight(t *testing.T, s billing.Service) billing.Order {
	t.Helper()
	rows, _, err := s.ListOrders(t.Context(), billing.OrderFilter{AccountID: accountID, State: "processing"})
	if err != nil {
		t.Fatal(err)
	}
	var pending []billing.Order
	for _, row := range rows {
		if row.Automatic {
			pending = append(pending, row)
		}
	}
	if len(pending) != 1 {
		t.Fatalf("expected one automatic order in flight, got %d", len(pending))
	}
	return pending[0]
}

func TestAutomaticAgreedPriceAndSectionIsolation(t *testing.T) {
	ctx := t.Context()
	s, now := storefront(t, "")
	checkout(t, s, billing.Purchase{TierID: "pro", OfferID: "period"}, "sub")
	renew := billing.Options{Section: "renew", AutoRenew: true, OfferID: "period"}
	configureAutomatic(t, s, renew)
	catalog, err := s.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Tiers[0].Offers[0].Price = "120"
	if _, err := s.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	configureAutomatic(t, s, renew)
	configureAutomatic(t, s, billing.Options{Section: "debug", DebugResult: "failed"})
	pref := configureAutomatic(t, s, billing.Options{Section: "topup", AutoTopup: true, Threshold: "5", Target: "10", DebugResult: "succeeded"})
	if pref.RenewalPrice != "100" || pref.DebugResult != "failed" || pref.RenewalStatus != "enabled" {
		t.Fatal(pref)
	}
	reconcile(t, s)
	*now = now.Add(100 * time.Hour)
	reconcile(t, s)
	pref = configureAutomatic(t, s, billing.Options{Section: "debug", DebugResult: "succeeded", AutoRenew: true, AutoTopup: true})
	if pref.TopupStatus != "failed" || pref.RenewalStatus != "paused" || pref.RenewalPrice != "100" {
		t.Fatal(pref)
	}
}

func TestAutomaticTopupReplacement(t *testing.T) {
	ctx := t.Context()
	s, _ := storefront(t, "")
	configureAutomatic(t, s, billing.Options{AutoTopup: true, Threshold: "5", Target: "10", DebugResult: "processing"})
	reconcile(t, s)
	old := inFlight(t, s)
	purchase := billing.Purchase{Amount: "6"}
	_, token, err := s.Preview(ctx, accountID, purchase)
	if err != nil {
		t.Fatal(err)
	}
	manual, err := s.Place(ctx, accountID, purchase, token, "manual", "debug")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDebug(ctx, accountID, manual.Number, "processing"); err != nil {
		t.Fatal(err)
	}
	configureAutomatic(t, s, billing.Options{Section: "topup", AutoTopup: true, Threshold: "5", Target: "20"})
	reconcile(t, s)
	current := inFlight(t, s)
	if current.Amount != "20" {
		t.Fatal(current)
	}
	for _, test := range []struct{ number, state, balance string }{
		{old.Number, "canceled", "0"},
		{current.Number, "succeeded", "20"},
		{manual.Number, "succeeded", "26"},
	} {
		if o, err := s.ResolveDebug(ctx, accountID, test.number, "succeeded"); err != nil || o.State != test.state || overview(t, s).Balance != test.balance {
			t.Fatalf("payment %s: %+v %v", test.number, o, err)
		}
	}
}

func TestAutomaticRenewalUsesCurrentTier(t *testing.T) {
	ctx := t.Context()
	s, now := storefront(t, "")
	checkout(t, s, billing.Purchase{TierID: "pro", OfferID: "period"}, "sub")
	sub := overview(t, s).Subscription
	configureAutomatic(t, s, billing.Options{AutoRenew: true, OfferID: "period", DebugResult: "processing"})
	*now = now.Add(100 * time.Hour)
	reconcile(t, s)
	renewal := inFlight(t, s)
	catalog, err := s.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tier := &catalog.Tiers[0]
	tier.Name, tier.BalanceOnly, tier.Windows = "Updated", true, nil
	if _, err := s.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	if o, err := s.ResolveDebug(ctx, accountID, renewal.Number, "succeeded"); err != nil || o.State != "succeeded" {
		t.Fatalf("renew: %+v %v", o, err)
	}
	v := overview(t, s)
	if !v.Subscription.Active || v.Subscription.ID != sub.ID || v.Subscription.TierName != tier.Name || !v.Subscription.BalanceOnly || len(v.Windows) != 0 {
		t.Fatal(v)
	}
	*now = now.Add(100 * time.Hour)
	reconcile(t, s)
	next := inFlight(t, s)
	configureAutomatic(t, s, billing.Options{Section: "renew"})
	if o, err := s.ResolveDebug(ctx, accountID, next.Number, "succeeded"); err != nil || o.State != "canceled" || overview(t, s).Subscription.Active {
		t.Fatalf("disabled renewal: %+v %v", o, err)
	}
}

func TestAutomaticReconciliationIsolation(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { reconcileIsolation(t, "") })
	t.Run("postgres", func(t *testing.T) { reconcileIsolation(t, postgresfixture.DSN(t)) })
}

func reconcileIsolation(t *testing.T, dsn string) {
	ctx := t.Context()
	s, now := storefront(t, dsn)
	// A manual checkout is not the worker's responsibility until expiration.
	if err := s.DB.BillingOrder.Create().SetNumber("manual").SetAccountID(accountID).SetIdempotencyKey("manual").
		SetKind("recharge").SetState("pending").SetCreatedAt(now.UnixMilli()).SetExpiresAt(now.Add(time.Hour).UnixMilli()).
		SetSnapshot([]byte("false")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	reconcile(t, s)
	var accounts []*ent.AccountCreate
	var prefs []*ent.BillingPreferenceCreate
	var orders []*ent.BillingOrderCreate
	for i := range 100 {
		id := fmt.Sprintf("bad-%d", i)
		accounts = append(accounts, s.DB.Account.Create().SetID(id).SetEmail(id+"@example.com").SetPasswordHash("").SetCreatedAt(0))
		prefs = append(prefs, s.DB.BillingPreference.Create().SetAccountID(id).SetThreshold("bad").SetTarget("1").SetTopupStatus("enabled").SetCheckBalance(true))
		orders = append(orders, s.DB.BillingOrder.Create().SetNumber(id).SetAccountID(id).SetIdempotencyKey(id).
			SetKind("recharge").SetState("processing").SetCreatedAt(0).SetExpiresAt(now.UnixMilli()).SetSnapshot([]byte("false")))
	}
	if err := s.DB.Account.CreateBulk(accounts...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.BillingPreference.CreateBulk(prefs...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.BillingOrder.CreateBulk(orders...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	configureAutomatic(t, s, billing.Options{AutoTopup: true, Threshold: "5", Target: "10"})
	if err := s.Reconcile(ctx); err == nil || overview(t, s).Balance != "10" {
		t.Fatalf("invalid rows should report an error without blocking later payments: %v", err)
	}
}

func TestAutomaticPendingRefund(t *testing.T) {
	s, _ := storefront(t, "")
	configureAutomatic(t, s, billing.Options{Section: "debug", DebugRefund: "pending"})
	checkout(t, s, billing.Purchase{TierID: "pro", OfferID: "period"}, "full")
	o := checkout(t, s, billing.Purchase{TierID: "basic", OfferID: "period"}, "switch")
	if o.RefundState != "pending" || o.Refund != "50" {
		t.Fatal(o)
	}
	reconcile(t, s)
	configureAutomatic(t, s, billing.Options{Section: "debug", DebugRefund: "failed"})
	reconcile(t, s)
	reconcile(t, s)
	if v := overview(t, s); v.Balance != "50" {
		t.Fatal(v)
	}
}
