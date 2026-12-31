package billing_test

import (
	"errors"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/testutil/postgresfixture"
)

func monthlyStore(t *testing.T, dsn string) (billing.Service, *time.Time) {
	t.Helper()
	svc, catalog, now := newBillingFixture(t, dsn)
	svc.Debug = true
	catalog.Plans = []billing.Plan{
		{ID: "monthly", Name: "Monthly", Term: "monthly", Published: true},
		{ID: "permanent", Name: "Permanent", Term: "unlimited", Published: true},
	}
	catalog.Tiers = []billing.Tier{
		{PlanID: "monthly", ID: "small", Label: "1x", Price: "10", Windows: catalog.Tiers[0].Windows},
		{PlanID: "monthly", ID: "large", Label: "2x", Price: "20", Unlimited: true},
		{PlanID: "permanent", ID: "forever", Price: "100", Unlimited: true},
	}
	if _, err := svc.SaveCatalog(t.Context(), audit.Actor{}, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	return svc, now
}

func instant(t *testing.T, when string) time.Time {
	t.Helper()
	value, err := time.Parse(time.RFC3339Nano, when)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestMonthlyAnniversaries(t *testing.T) {
	for _, tc := range []struct{ name, zone, start, first, second string }{
		{"short month", "", "2023-01-31T01:02:03.456+08:00", "2023-02-28T01:02:03.456+08:00", "2023-03-31T01:02:03.456+08:00"},
		{"leap year", "UTC", "2024-01-30T23:50:00Z", "2024-02-29T23:50:00Z", "2024-03-30T23:50:00Z"},
		{"spring gap", "America/New_York", "2024-02-10T02:30:00-05:00", "2024-03-10T03:30:00-04:00", "2024-04-10T02:30:00-04:00"},
		{"fall overlap", "America/New_York", "2024-10-03T01:30:00-04:00", "2024-11-03T01:30:00-04:00", "2024-12-03T01:30:00-05:00"},
		{"half-hour gap", "Australia/Lord_Howe", "2024-09-06T02:10:00+10:30", "2024-10-06T02:40:00+11:00", "2024-11-06T02:10:00+11:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			svc, now := monthlyStore(t, "")
			*now = instant(t, tc.start)
			if tc.zone != "" {
				if err := svc.DB.AccountPreference.Create().SetAccountID(accountID).SetCalendarTimezone(tc.zone).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			sub := update(t, svc, billing.AccountUpdate{Operation: "open", TierID: "small", IdempotencyKey: "open"}).Subscription
			if !sub.Monthly || sub.EndsAt != instant(t, tc.first).UnixMilli() {
				t.Fatalf("first boundary = %v, want %s", time.UnixMilli(sub.EndsAt), tc.first)
			}
			if err := svc.DB.AccountPreference.Update().SetCalendarTimezone("Pacific/Honolulu").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			renewed := update(t, svc, billing.AccountUpdate{Operation: "renew", IdempotencyKey: "renew"}).Subscription
			if sub.ID != renewed.ID || renewed.EndsAt != instant(t, tc.second).UnixMilli() {
				t.Fatalf("second boundary = %v, want %s", time.UnixMilli(renewed.EndsAt), tc.second)
			}
		})
	}
}

func TestMonthlyCheckout(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { monthlyCheckout(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { monthlyCheckout(t, postgresfixture.DSN(t)) })
}

func monthlyCheckout(t *testing.T, dsn string) {
	ctx := t.Context()
	svc, now := monthlyStore(t, dsn)
	*now = instant(t, "2024-01-31T12:00:00+08:00")
	product := billing.Purchase{TierID: "small", OfferID: "small"}
	preview, token, err := svc.Preview(ctx, accountID, product)
	if err != nil || !preview.Monthly || preview.EndsAt != instant(t, "2024-02-29T12:00:00+08:00").UnixMilli() {
		t.Fatalf("monthly quote = %+v, %v", preview, err)
	}
	pending, err := svc.Place(ctx, accountID, product, token, "first", "debug")
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Minute)
	paid, err := svc.ResolveDebug(ctx, accountID, pending.Number, "succeeded")
	if err != nil || paid.StartsAt != now.UnixMilli() || paid.EndsAt != instant(t, "2024-02-29T12:02:00+08:00").UnixMilli() {
		t.Fatalf("settled term = %+v, %v", paid, err)
	}
	if err := svc.DB.AccountPreference.Create().SetAccountID(accountID).SetCalendarTimezone("America/New_York").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Configure(ctx, accountID, billing.Options{Section: "renew", AutoRenew: true, OfferID: "large"}); !errors.Is(err, billing.ErrOffer) {
		t.Fatalf("renewal using sibling price = %v", err)
	}
	renewal := checkout(t, svc, product, "renew")
	if renewal.StartsAt != paid.EndsAt || renewal.EndsAt != instant(t, "2024-03-31T12:02:00+08:00").UnixMilli() {
		t.Fatalf("paid renewal = %+v", renewal)
	}
	code, err := svc.CreateCode(ctx, audit.Actor{}, billing.Code{TierID: "small"})
	if err != nil || !code.Monthly {
		t.Fatalf("monthly code = %+v, %v", code, err)
	}
	redeemed := checkout(t, svc, billing.Purchase{Code: code.Code}, "redeem")
	if !redeemed.Monthly || redeemed.StartsAt != renewal.EndsAt || redeemed.EndsAt != instant(t, "2024-04-30T12:02:00+08:00").UnixMilli() {
		t.Fatalf("code extension = %+v", redeemed)
	}
	*now = instant(t, "2024-02-10T02:30:00-05:00")
	changed := checkout(t, svc, billing.Purchase{TierID: "large", OfferID: "large"}, "change")
	if changed.Operation != "change" || changed.StartsAt != now.UnixMilli() || changed.EndsAt != instant(t, "2024-03-10T03:30:00-04:00").UnixMilli() {
		t.Fatalf("new tier did not reset calendar anchor: %+v", changed)
	}
	configureAutomatic(t, svc, billing.Options{Section: "renew", AutoRenew: true, OfferID: "large"})
	*now = time.UnixMilli(changed.EndsAt).Add(5 * time.Minute)
	reconcile(t, svc)
	orders, _, err := svc.ListOrders(ctx, billing.OrderFilter{AccountID: accountID})
	if err != nil || !orders[0].Automatic || !orders[0].Monthly || orders[0].StartsAt != changed.EndsAt ||
		orders[0].EndsAt != instant(t, "2024-04-10T02:30:00-04:00").UnixMilli() || overview(t, svc).Subscription.EndsAt != orders[0].EndsAt {
		t.Fatalf("delayed automatic renewal = %+v, %v", orders, err)
	}
	*now = instant(t, "2024-05-10T02:30:00-04:00")
	reconcile(t, svc)
	if p, err := svc.Preferences(ctx, accountID); err != nil || p.RenewalStatus != "paused" || overview(t, svc).Subscription.Active {
		t.Fatalf("missed a full renewal period: %+v, %v", p, err)
	}
}

func TestPlanTermOverrides(t *testing.T) {
	ctx := t.Context()
	svc, _ := monthlyStore(t, "")
	for _, id := range []string{"small", "forever"} {
		input := billing.AccountUpdate{Operation: "open", TierID: id, Duration: time.Hour, IdempotencyKey: "override"}
		if _, err := svc.UpdateAccount(ctx, audit.Actor{}, accountID, input); !errors.Is(err, billing.ErrInvalid) {
			t.Fatalf("opened %s with custom duration: %v", id, err)
		}
		if _, err := svc.CreateCode(ctx, audit.Actor{}, billing.Code{TierID: id, Duration: time.Hour}); !errors.Is(err, billing.ErrCodeInvalid) {
			t.Fatalf("created custom duration code for %s: %v", id, err)
		}
	}
	update(t, svc, billing.AccountUpdate{Operation: "open", TierID: "small", IdempotencyKey: "open"})
	if _, err := svc.UpdateAccount(ctx, audit.Actor{}, accountID, billing.AccountUpdate{Operation: "renew", Permanent: true, IdempotencyKey: "renew"}); !errors.Is(err, billing.ErrInvalid) {
		t.Fatalf("changed monthly subscription to permanent via renewal: %v", err)
	}
	permanent := checkout(t, svc, billing.Purchase{TierID: "forever", OfferID: "forever"}, "permanent")
	if permanent.Monthly || permanent.EndsAt != 0 || overview(t, svc).Subscription.EndsAt != 0 {
		t.Fatalf("permanent subscription = %+v", permanent)
	}
	if _, err := svc.Configure(ctx, accountID, billing.Options{Section: "renew", AutoRenew: true, OfferID: "forever"}); !errors.Is(err, billing.ErrSubscription) {
		t.Fatalf("enabled auto-renewal on permanent tier: %v", err)
	}
}

func TestMonthlyPlanBecomesPermanent(t *testing.T) {
	ctx := t.Context()
	svc, now := monthlyStore(t, "")
	product := billing.Purchase{TierID: "small", OfferID: "small"}
	checkout(t, svc, product, "monthly")
	initial := overview(t, svc).Subscription
	configureAutomatic(t, svc, billing.Options{Section: "renew", AutoRenew: true, OfferID: "small"})
	request, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, request, "2")
	code, err := svc.CreateCode(ctx, audit.Actor{}, billing.Code{TierID: "small"})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := svc.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Plans[0].Term = "unlimited"
	if _, err := svc.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	if current := overview(t, svc).Subscription; !current.Monthly || current.EndsAt != initial.EndsAt {
		t.Fatalf("catalog change altered a purchased monthly term: %+v", current)
	}
	permanent := checkout(t, svc, product, "permanent")
	current := overview(t, svc)
	if permanent.Operation != "renew" || current.Subscription.ID != initial.ID || current.Subscription.Monthly ||
		current.Subscription.EndsAt != 0 || current.Windows[0].Used != "2" {
		t.Fatalf("permanent conversion = %+v", current)
	}
	if pref, err := svc.Preferences(ctx, accountID); err != nil || pref.RenewalStatus != "" {
		t.Fatalf("permanent renewal preference = %+v, %v", pref, err)
	}
	update(t, svc, billing.AccountUpdate{Operation: "end", IdempotencyKey: "end"})
	redeemed := checkout(t, svc, billing.Purchase{Code: code.Code}, "redeem")
	if !redeemed.Monthly || redeemed.EndsAt != initial.EndsAt {
		t.Fatalf("redemption lost its issued term: %+v", redeemed)
	}
	if sub := update(t, svc, billing.AccountUpdate{Operation: "renew", IdempotencyKey: "renew"}).Subscription; sub.EndsAt != 0 || sub.Monthly {
		t.Fatalf("admin renewal did not use the new term: %+v", sub)
	}
}

func TestFixedTermToMonthly(t *testing.T) {
	for _, route := range []string{"admin", "purchase", "redeem"} {
		t.Run(route+"/SQLite", func(t *testing.T) { fixedTermToMonthly(t, "", route) })
		t.Run(route+"/PostgreSQL", func(t *testing.T) { fixedTermToMonthly(t, postgresfixture.DSN(t), route) })
	}
}

func fixedTermToMonthly(t *testing.T, dsn, route string) {
	ctx := t.Context()
	svc, catalog, now := newBillingFixture(t, dsn)
	svc.Debug = true
	*now = instant(t, "2024-01-29T23:30:00-05:00")
	initial := update(t, svc, billing.AccountUpdate{Operation: "open", TierID: "pro", IdempotencyKey: "open"}).Subscription
	id, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, id, "2")
	catalog.Plans = []billing.Plan{{ID: "monthly", Name: "Monthly", Term: "monthly", Published: true}}
	catalog.Tiers[0].PlanID, catalog.Tiers[0].Price = "monthly", "10"
	if _, err := svc.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	if err := svc.DB.AccountPreference.Create().SetAccountID(accountID).SetCalendarTimezone("America/New_York").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	firstEnd := instant(t, "2024-02-29T23:30:00-05:00").UnixMilli()
	if route == "admin" {
		update(t, svc, billing.AccountUpdate{Operation: "renew", IdempotencyKey: "admin"})
	} else {
		product := billing.Purchase{TierID: "pro", OfferID: "pro"}
		if route == "redeem" {
			code, err := svc.CreateCode(ctx, audit.Actor{}, billing.Code{TierID: "pro"})
			if err != nil {
				t.Fatal(err)
			}
			product = billing.Purchase{Code: code.Code}
		}
		quote, _, err := svc.Preview(ctx, accountID, product)
		if err != nil || quote.StartsAt != initial.EndsAt || quote.EndsAt != firstEnd {
			t.Fatalf("monthly conversion quote = %+v, %v", quote, err)
		}
		if order := checkout(t, svc, product, route); order.StartsAt != initial.EndsAt || order.EndsAt != firstEnd {
			t.Fatalf("monthly conversion order = %+v", order)
		}
	}
	current := overview(t, svc)
	sub := current.Subscription
	if !sub.Monthly || sub.DefaultDuration != 0 || sub.ID != initial.ID || sub.StartsAt != initial.StartsAt ||
		sub.EndsAt != firstEnd || current.Windows[0].Used != "2" {
		t.Fatalf("monthly conversion = %+v, %+v", sub, current.Windows)
	}
	if err := svc.DB.AccountPreference.Update().SetCalendarTimezone("Asia/Shanghai").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	configureAutomatic(t, svc, billing.Options{Section: "renew", AutoRenew: true, OfferID: "pro"})
	*now = time.UnixMilli(firstEnd)
	reconcile(t, svc)
	if renewed := overview(t, svc).Subscription; renewed.EndsAt != instant(t, "2024-03-31T23:30:00-04:00").UnixMilli() || renewed.ID != initial.ID {
		t.Fatalf("automatic renewal lost the converted anchor: %+v", renewed)
	}
}
