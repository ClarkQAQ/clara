package billing_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/testutil/postgresfixture"
)

func storefront(t *testing.T, dsn string) (billing.Service, *time.Time) {
	t.Helper()
	s, settings, now := newBillingFixture(t, dsn)
	s.Debug = true
	for i, price := range []string{"100", "120", "50"} {
		tier := settings.Tiers[0]
		tier.ID = []string{"pro", "plus", "basic"}[i]
		tier.Name = tier.ID
		tier.Published = true
		tier.Offers = []billing.Offer{{ID: "period", Name: "Term", Price: price, Duration: 100 * time.Hour}}
		if i == 0 {
			settings.Tiers[0] = tier
		} else {
			settings.Tiers = append(settings.Tiers, tier)
		}
	}
	settings.Topups = []billing.Topup{{ID: "deal", Price: "10", Amount: "12"}}
	if _, err := s.SaveCatalog(t.Context(), audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	return s, now
}

func checkout(t *testing.T, s billing.Service, p billing.Purchase, key string) billing.Order {
	t.Helper()
	ctx := t.Context()
	q, token, err := s.Preview(ctx, accountID, p)
	if err != nil {
		t.Fatal(err)
	}
	provider := ""
	if q.Due != "0" {
		provider = "debug"
	}
	o, err := s.Place(ctx, accountID, p, token, key, provider)
	if err != nil {
		t.Fatal(err)
	}
	if o.State == "pending" {
		o, err = s.ResolveDebug(ctx, accountID, o.Number, "succeeded")
		if err != nil {
			t.Fatal(err)
		}
	}
	if o.State != "succeeded" {
		t.Fatalf("state %s", o.State)
	}
	return o
}

func TestProratedSwitchAndRefund(t *testing.T) {
	s, now := storefront(t, "")
	pro := billing.Purchase{TierID: "pro", OfferID: "period"}
	first := checkout(t, s, pro, "first")
	*now = now.Add(20 * time.Hour)
	second := checkout(t, s, billing.Purchase{TierID: "plus", OfferID: "period"}, "second")
	if second.Credit != "80" || second.Due != "40" || second.Funds[0].PaymentID != first.Number {
		t.Fatal(second)
	}
	*now = now.Add(25 * time.Hour)
	third := checkout(t, s, billing.Purchase{TierID: "basic", OfferID: "period"}, "third")
	if third.Credit != "50" || third.Due != "0" || third.Refund != "40" || third.RefundState != "succeeded" || len(third.Refunds) != 2 || third.Refunds[0].PaymentID != first.Number || third.Refunds[1].PaymentID != second.Number {
		t.Fatal(third)
	}
	if _, err := s.Configure(t.Context(), accountID, billing.Options{DebugRefund: "failed"}); err != nil {
		t.Fatal(err)
	}
	code, err := s.CreateCode(t.Context(), audit.Actor{}, billing.Code{TierID: "pro", Duration: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	fourth := checkout(t, s, billing.Purchase{Code: code.Code}, "fourth")
	if fourth.Refund != "50" || fourth.RefundState != "balance" || overview(t, s).Balance != "50" {
		t.Fatal(fourth)
	}
	fifth := checkout(t, s, pro, "fifth")
	if fifth.Operation != "renew" || fifth.StartsAt != fourth.EndsAt || fifth.Due != "100" {
		t.Fatal(fifth)
	}
	sixth := checkout(t, s, billing.Purchase{TierID: "plus", OfferID: "period"}, "sixth")
	if sixth.Credit != "100" || sixth.Due != "20" {
		t.Fatal(sixth)
	}
}

func TestConcurrentCheckout(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { checkoutRace(t, "") })
	t.Run("postgres", func(t *testing.T) { checkoutRace(t, postgresfixture.DSN(t)) })
}

func TestConcurrentRedemptionAcrossAccounts(t *testing.T) {
	run := func(t *testing.T, dsn string) {
		s, _ := storefront(t, dsn)
		ctx := t.Context()
		accounts := []string{accountID, "other", "third"}
		for _, id := range accounts[1:] {
			if err := s.DB.Account.Create().SetID(id).SetEmail(id + "@example.test").
				SetPasswordHash("").SetCreatedAt(0).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		code, err := s.CreateCode(ctx, audit.Actor{}, billing.Code{Amount: "1.5", MaxUses: 2, PerAccount: 1})
		if err != nil {
			t.Fatal(err)
		}
		purchase := billing.Purchase{Code: code.Code}
		tokens := make(map[string]string)
		for _, id := range accounts {
			_, token, err := s.Preview(ctx, id, purchase)
			if err != nil {
				t.Fatal(err)
			}
			tokens[id] = token
		}
		var wg sync.WaitGroup
		for _, id := range accounts {
			for _, key := range []string{"one", "two"} {
				wg.Go(func() {
					o, err := s.Place(ctx, id, purchase, tokens[id], key, "")
					if errors.Is(err, billing.ErrCodeLimit) {
						return
					}
					if err != nil {
						t.Error(err)
						return
					}
					replay, err := s.Place(ctx, id, purchase, tokens[id], key, "")
					if err != nil || replay.Number != o.Number {
						t.Errorf("redemption replay for %s: %+v %v", id, replay, err)
					}
				})
			}
		}
		wg.Wait()
		entries, _, err := s.BalanceEntries(ctx, billing.BalanceFilter{Kind: "redeem"})
		if err != nil || len(entries) != 2 || entries[0].AccountID == entries[1].AccountID {
			t.Fatalf("unexpected credits: %+v %v", entries, err)
		}
		for _, entry := range entries {
			if entry.Delta != "1.5" || entry.BalanceAfter != "1.5" {
				t.Fatal(entry)
			}
		}
	}
	t.Run("sqlite", func(t *testing.T) { run(t, "") })
	t.Run("postgres", func(t *testing.T) { run(t, postgresfixture.DSN(t)) })
}

func checkoutRace(t *testing.T, dsn string) {
	ctx := t.Context()
	s, now := storefront(t, dsn)
	code, err := s.CreateCode(ctx, audit.Actor{}, billing.Code{Amount: "10", MaxUses: 1})
	if err != nil {
		t.Fatal(err)
	}
	p := billing.Purchase{Code: code.Code}
	_, token, err := s.Preview(ctx, accountID, p)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, key := range []string{"a", "b", "c"} {
		wg.Go(func() {
			_, err := s.Place(ctx, accountID, p, token, key, "")
			if err != nil && !errors.Is(err, billing.ErrCodeLimit) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if overview(t, s).Balance != "10" {
		t.Fatal("multiple redemptions")
	}
	q := billing.Purchase{TopupID: "deal"}
	_, token, err = s.Preview(ctx, accountID, q)
	if err != nil {
		t.Fatal(err)
	}
	order, err := s.Place(ctx, accountID, q, token, "pay", "debug")
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		wg.Go(func() {
			if _, err := s.ResolveDebug(ctx, accountID, order.Number, "succeeded"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	repeat, err := s.Place(ctx, accountID, q, token, "pay", "debug")
	if err != nil || repeat.Number != order.Number || overview(t, s).Balance != "22" {
		t.Fatalf("replay: %+v %v", repeat, err)
	}
	*now = now.Add(time.Hour)
	if _, err = s.Place(ctx, accountID, q, token, "expired", "debug"); !errors.Is(err, billing.ErrQuote) {
		t.Fatal(err)
	}
	s.Debug = false
	_, token, _ = s.Preview(ctx, accountID, q)
	if _, err = s.Place(ctx, accountID, q, token, "off", "debug"); !errors.Is(err, billing.ErrPayment) {
		t.Fatal(err)
	}
}

func TestAutomaticBilling(t *testing.T) {
	s, now := storefront(t, "")
	ctx := t.Context()
	original := checkout(t, s, billing.Purchase{TierID: "pro", OfferID: "period"}, "sub")
	opt := billing.Options{AutoRenew: true, OfferID: "period", AutoTopup: true, Threshold: "10", Target: "15"}
	if _, err := s.Configure(ctx, accountID, opt); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if overview(t, s).Balance != "15" {
		t.Fatal("initial top up")
	}
	update(t, s, billing.AccountUpdate{BalanceDelta: "-6.12345678901234", IdempotencyKey: "debit"})
	*now = now.Add(100 * time.Hour)
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	v := overview(t, s)
	if v.Balance != "15" || !v.Subscription.Active || v.Subscription.EndsAt != original.EndsAt+(100*time.Hour).Milliseconds() {
		t.Fatal(v)
	}
	orders, _, err := s.ListOrders(ctx, billing.OrderFilter{AccountID: accountID})
	if err != nil || len(orders) != 4 {
		t.Fatalf("orders %d: %v", len(orders), err)
	}
	catalog, err := s.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Tiers[0].Offers[0].Price = "150"
	if _, err := s.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(100 * time.Hour)
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	pref, err := s.Preferences(ctx, accountID)
	if err != nil || pref.RenewalStatus != "paused" {
		t.Fatalf("preference %+v %v", pref, err)
	}
}

func TestRefundRecoveryAndRedemptionLimits(t *testing.T) {
	ctx := t.Context()
	s, now := storefront(t, "")
	checkout(t, s, billing.Purchase{TierID: "pro", OfferID: "period"}, "pro")
	*now = now.Add(time.Minute)
	if _, err := s.Configure(ctx, accountID, billing.Options{Section: "debug", DebugRefund: "pending"}); err != nil {
		t.Fatal(err)
	}
	code, err := s.CreateCode(ctx, audit.Actor{}, billing.Code{TierID: "plus", PerAccount: 1, Duration: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	o := checkout(t, s, billing.Purchase{Code: code.Code}, "switch")
	if o.RefundState != "pending" || o.Refund != "99.98" {
		t.Fatal(o)
	}
	if _, _, err := s.Preview(ctx, accountID, billing.Purchase{Code: code.Code}); !errors.Is(err, billing.ErrCodeLimit) {
		t.Fatal(err)
	}
	if _, err := s.Configure(ctx, accountID, billing.Options{Section: "debug", DebugRefund: "failed"}); err != nil {
		t.Fatal(err)
	}
	restarted := billing.Service{DB: s.DB, Debug: true, Currency: s.Currency, Now: s.Now}
	for range 2 {
		if err := restarted.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if overview(t, s).Balance != "99.98" {
		t.Fatal("refund not applied exactly once")
	}
	promo, err := s.CreateCode(ctx, audit.Actor{}, billing.Code{Amount: "1", ExpiresAt: now.Add(time.Minute).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	p := billing.Purchase{Code: promo.Code}
	checkout(t, s, p, "promo1")
	checkout(t, s, p, "promo2")
	*now = now.Add(time.Minute)
	if _, _, err := s.Preview(ctx, accountID, p); !errors.Is(err, billing.ErrCodeExpired) {
		t.Fatal(err)
	}
	if overview(t, s).Balance != "101.98" {
		t.Fatal("unlimited code")
	}
}
