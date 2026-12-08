package billing_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/billing"
	"clara/internal/db/ent"
	"clara/internal/db/entstore"
	"clara/internal/runtimesettings"
	"clara/internal/testutil/postgresfixture"
)

const accountID = "account_billing_fixture"

func TestSubscriptionWindowsAndBalanceSettlement(t *testing.T) {
	ctx := t.Context()
	svc, _, now := newBillingFixture(t, "")
	update(t, svc, billing.AccountUpdate{IdempotencyKey: "open", Operation: "open", TierID: "pro", BalanceDelta: "3"})
	firstRequest, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	secondRequest, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatalf("second request must be admitted while the quota is still available: %v", err)
	}
	if charge := finish(t, svc, firstRequest, "12"); charge.Source != "subscription" || charge.QuotaAmount != "10" || charge.BalanceAmount != "0" {
		t.Fatalf("subscription charge = %+v", charge)
	}
	if charge := finish(t, svc, secondRequest, "4"); charge.Source != "subscription" || charge.QuotaAmount != "0" || charge.BalanceAmount != "0" {
		t.Fatalf("concurrent request switched source: %+v", charge)
	}
	thirdRequest, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	if charge := finish(t, svc, thirdRequest, "4.00000000000001"); charge.Source != "balance" || charge.BalanceAmount != "4.00000000000001" {
		t.Fatalf("balance charge = %+v", charge)
	}
	if _, err := reserve(t, svc, *now); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("negative balance was admitted: %v", err)
	}
	value := overview(t, svc)
	if value.Balance != "-1.00000000000001" || value.Windows[0].Remaining != "0" || value.Windows[1].Remaining != "25" {
		t.Fatalf("unexpected billing overview: %+v", value)
	}
	if charge := finish(t, svc, thirdRequest, "4.00000000000001"); charge != (billing.Charge{}) {
		t.Fatalf("duplicate completion changed the ledger: %+v", charge)
	}
	if _, err := svc.DB.RequestLog.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DB.AuditEntry.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := svc.DB.BillingCharge.Get(ctx, thirdRequest)
	if err != nil || row.Amount != "4.00000000000001" || row.Currency != "CNY" || row.Source != "balance" || row.QuotaAmount != "0" || row.BalanceAmount != row.Amount {
		t.Fatalf("request settlement did not survive log clearance: %+v, %v", row, err)
	}
	adjustment, err := svc.DB.BillingAdjustment.Query().Only(ctx)
	if err != nil || adjustment.BalanceDelta != "3" || adjustment.Currency != row.Currency {
		t.Fatalf("independent adjustment was lost: %+v, %v", adjustment, err)
	}
}

func TestInFlightAcrossWindowAndSubscriptionChanges(t *testing.T) {
	svc, settings, now := newBillingFixture(t, "")
	started := *now
	sub := update(t, svc, billing.AccountUpdate{IdempotencyKey: "open", Operation: "open", TierID: "pro"}).Subscription
	oldRequest, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = settings.Update(t.Context(), audit.Actor{}, 0, func(value *runtimesettings.Values) error {
		value.Billing.Tiers[0].Windows[0].Amount = "15"
		value.Billing.Tiers[0].Windows[0].Period = 2 * time.Hour
		value.Billing.Tiers[0].Windows = value.Billing.Tiers[0].Windows[:1]
		alt := value.Billing.Tiers[0]
		alt.ID, alt.Name = "replacement", "\u5176\u4ed6\u6863\u4f4d"
		value.Billing.Tiers = append(value.Billing.Tiers, alt)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	current := overview(t, svc)
	if len(current.Windows) != 2 || current.Windows[0].Amount != "15" || current.Windows[0].ResetsAt != started.Add(5*time.Hour).UnixMilli() || current.Windows[0].NextPeriod != 2*time.Hour {
		t.Fatalf("settings did not apply at their intended boundaries: %+v", current.Windows)
	}
	*now = started.Add(5 * time.Hour)
	newRequest, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	if charge := finish(t, svc, oldRequest, "12"); charge.QuotaAmount != "12" {
		t.Fatalf("wrong original window charge: %+v", charge)
	}
	current = overview(t, svc)
	if current.Windows[0].Used != "0" || current.Windows[1].Used != "12" || current.Windows[0].Period != 2*time.Hour || current.Windows[0].ResetsAt != started.Add(7*time.Hour).UnixMilli() {
		t.Fatalf("late settlement charged incorrect windows: %+v", current.Windows)
	}
	*now = now.Add(time.Millisecond)
	replacement := update(t, svc, billing.AccountUpdate{IdempotencyKey: "change", Operation: "change", TierID: "replacement"})
	if replacement.Subscription.ID == sub.ID || len(replacement.Windows) != 1 {
		t.Fatalf("reopening did not capture new plan structure: %+v", replacement)
	}
	finish(t, svc, newRequest, "3")
	if current := overview(t, svc); current.Windows[0].Used != "0" {
		t.Fatalf("old reservation was deducted from replacement subscription: %+v", current)
	}
}

func TestBalanceArithmeticMayExceedIndividualAdjustmentPrecision(t *testing.T) {
	svc, _, now := newBillingFixture(t, "")
	maximum := strings.Repeat("9", 64)
	update(t, svc, billing.AccountUpdate{IdempotencyKey: "large", BalanceDelta: maximum})
	update(t, svc, billing.AccountUpdate{IdempotencyKey: "one", BalanceDelta: "1"})
	request, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, request, "1")
	if balance := overview(t, svc).Balance; balance != maximum {
		t.Fatalf("balance after charging 1 = %s", balance)
	}
}

func TestRenewalAndAdjustmentReplay(t *testing.T) {
	svc, settings, now := newBillingFixture(t, "")
	initial := update(t, svc, billing.AccountUpdate{IdempotencyKey: "open", Operation: "open", TierID: "pro", Duration: time.Hour})
	if initial.Windows[0].ResetsAt != 0 || initial.Windows[1].ResetsAt != 0 {
		t.Fatalf("reset is scheduled past subscription expiry: %+v", initial.Windows)
	}
	_, err := settings.Update(t.Context(), audit.Actor{}, 0, func(value *runtimesettings.Values) error {
		value.Billing.Tiers = nil
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	input := billing.AccountUpdate{IdempotencyKey: "renew", Operation: "renew", BalanceDelta: "2.5"}
	first, second := update(t, svc, input), update(t, svc, input)
	if first.Subscription.ID != initial.Subscription.ID || first.Subscription.EndsAt != initial.Subscription.EndsAt+48*time.Hour.Milliseconds() ||
		second.Subscription.EndsAt != first.Subscription.EndsAt || first.Balance != "2.5" || second.Balance != "2.5" {
		t.Fatalf("renewal and credit replay changed state: %+v, %+v", first, second)
	}
	input.BalanceDelta = "2.6"
	if _, err := svc.UpdateAccount(t.Context(), audit.Actor{}, accountID, input); !errors.Is(err, billing.ErrConflict) {
		t.Fatalf("idempotency key was reused: %v", err)
	}
	*now = time.UnixMilli(first.Subscription.EndsAt)
	if current := overview(t, svc); current.Subscription.Active || len(current.Windows) != 0 {
		t.Fatalf("quota remains available at expiry: %+v", current)
	}
	if _, err := svc.UpdateAccount(t.Context(), audit.Actor{}, accountID, billing.AccountUpdate{
		IdempotencyKey: "renew-again", Operation: "renew",
	}); !errors.Is(err, billing.ErrSubscription) {
		t.Fatalf("renewed an expired plan: %v", err)
	}
	if err := (billing.Service{DB: svc.DB, Currency: "USD"}).EnsureCurrency(t.Context()); !errors.Is(err, billing.ErrCurrency) {
		t.Fatalf("existing ledger was accepted in another currency: %v", err)
	}
}

func TestPermanentSubscriptionBilling(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { permanentSubscriptionBilling(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { permanentSubscriptionBilling(t, postgresfixture.DSN(t)) })
}

func permanentSubscriptionBilling(t *testing.T, dsn string) {
	ctx := t.Context()
	svc, settings, now := newBillingFixture(t, dsn)
	values, err := settings.Update(ctx, audit.Actor{}, 0, func(value *runtimesettings.Values) error {
		tier := &value.Billing.Tiers[0]
		tier.DefaultDuration = 0
		tier.NoExpiration = true
		value.Billing.DefaultTierID = tier.ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DB.Write(ctx, func(tx *ent.Tx) error {
		return billing.AssignDefault(ctx, tx, values.Billing, accountID, now.UnixMilli())
	}); err != nil {
		t.Fatal(err)
	}
	start := *now
	current := overview(t, svc)
	if sub := current.Subscription; sub == nil || !sub.Active || sub.Unlimited || sub.EndsAt != 0 || sub.DefaultDuration != 0 {
		t.Fatalf("unexpected permanent subscription: %+v", sub)
	}
	if len(current.Windows) != 2 || current.Windows[0].ResetsAt != start.Add(5*time.Hour).UnixMilli() {
		t.Fatalf("permanent subscription did not schedule quota resets: %+v", current.Windows)
	}
	request, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	if charge := finish(t, svc, request, "4"); charge.Source != "subscription" || charge.QuotaAmount != "4" {
		t.Fatalf("wrong permanent subscription charge: %+v", charge)
	}
	_, err = settings.Update(ctx, audit.Actor{}, values.Revision, func(value *runtimesettings.Values) error {
		value.Billing.Tiers[0].Windows[0].Amount = "15"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if window := overview(t, svc).Windows[0]; window.Remaining != "11" {
		t.Fatalf("quota settings did not apply to the permanent subscription: %+v", window)
	}
	*now = start.Add(5 * time.Hour)
	request, err = reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	if charge := finish(t, svc, request, "12"); charge.QuotaAmount != "12" {
		t.Fatalf("quota did not reset for the permanent subscription: %+v", charge)
	}
	_, err = svc.UpdateAccount(ctx, audit.Actor{}, accountID, billing.AccountUpdate{IdempotencyKey: "renew", Operation: "renew", Duration: time.Hour})
	if detail, _ := apperror.Details(err); !errors.Is(err, billing.ErrSubscription) || detail.Reason != "subscription_no_expiration" {
		t.Fatalf("permanent subscription renewal error = %v, %+v", err, detail)
	}
	pending, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Millisecond)
	ended := update(t, svc, billing.AccountUpdate{IdempotencyKey: "end", Operation: "end"})
	if ended.Subscription.Active || ended.Subscription.EndsAt != now.UnixMilli() || len(ended.Windows) != 0 {
		t.Fatalf("permanent subscription did not end immediately: %+v", ended)
	}
	if charge := finish(t, svc, pending, "2"); charge.QuotaAmount != "2" {
		t.Fatalf("ending the subscription invalidated a pending charge: %+v", charge)
	}
	if _, err := reserve(t, svc, *now); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("ended subscription was used at its end timestamp: %v", err)
	}
}

func TestFiniteOverrideOfPermanentTier(t *testing.T) {
	svc, settings, now := newBillingFixture(t, "")
	_, err := settings.Update(t.Context(), audit.Actor{}, 0, func(value *runtimesettings.Values) error {
		tier := &value.Billing.Tiers[0]
		tier.DefaultDuration = 0
		tier.NoExpiration = true
		tier.Unlimited = true
		tier.Windows = nil
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := update(t, svc, billing.AccountUpdate{IdempotencyKey: "open-finite", Operation: "open", TierID: "pro", Duration: time.Hour}).Subscription
	if initial.EndsAt != now.Add(time.Hour).UnixMilli() || initial.DefaultDuration != time.Hour || !initial.Unlimited || !initial.Active {
		t.Fatalf("finite override did not set a finite renewal default: %+v", initial)
	}
	renewed := update(t, svc, billing.AccountUpdate{IdempotencyKey: "renew", Operation: "renew"}).Subscription
	if renewed.ID != initial.ID || renewed.EndsAt != now.Add(2*time.Hour).UnixMilli() {
		t.Fatalf("renewal did not use the finite override duration: %+v", renewed)
	}
	*now = time.UnixMilli(renewed.EndsAt)
	if _, err := reserve(t, svc, *now); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("finite subscription was used at its expiry timestamp: %v", err)
	}
	permanent := update(t, svc, billing.AccountUpdate{IdempotencyKey: "open-permanent", Operation: "open", TierID: "pro"}).Subscription
	if permanent.EndsAt != 0 || !permanent.Active || !permanent.Unlimited {
		t.Fatalf("opening with the tier default did not start a permanent subscription: %+v", permanent)
	}
	request, err := reserve(t, svc, now.AddDate(1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if charge := finish(t, svc, request, "1"); charge.Source != "subscription" || charge.QuotaAmount != "1" {
		t.Fatalf("wrong charge for permanent subscription with unlimited quota: %+v", charge)
	}
}

func TestConcurrentBalanceSettlement(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { concurrentBalanceSettlement(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { concurrentBalanceSettlement(t, postgresfixture.DSN(t)) })
}

func concurrentBalanceSettlement(t *testing.T, dsn string) {
	svc, _, now := newBillingFixture(t, dsn)
	update(t, svc, billing.AccountUpdate{IdempotencyKey: "credit", BalanceDelta: "1"})
	var reservations []int64
	for range 3 {
		id, err := reserve(t, svc, *now)
		if err != nil {
			t.Fatal(err)
		}
		reservations = append(reservations, id)
	}
	completions := append(reservations, reservations[0])
	results := make(chan error, len(completions))
	start := make(chan struct{})
	ctx := t.Context()
	for _, id := range completions {
		go func() {
			<-start
			results <- svc.DB.Write(ctx, func(tx *ent.Tx) error {
				_, err := svc.Settle(ctx, tx, id, "0.9", "CNY")
				return err
			})
		}()
	}
	close(start)
	for range completions {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if value := overview(t, svc); value.Balance != "-1.7" {
		t.Fatalf("concurrent settlement changed the balance to %s", value.Balance)
	}
	if count, err := svc.DB.BillingCharge.Query().Count(ctx); err != nil || count != len(reservations) {
		t.Fatalf("billing charges count = %d, %v", count, err)
	}
}

func newBillingFixture(t *testing.T, dsn string) (billing.Service, *runtimesettings.Store, *time.Time) {
	t.Helper()
	ctx := t.Context()
	db, err := entstore.Initialize(ctx, entstore.Config{DataRoot: t.TempDir(), DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Account.Create().SetID(accountID).SetEmail("billing@example.com").SetPasswordHash("").SetCreatedAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	defaults := runtimesettings.Defaults()
	defaults.Billing = billing.Settings{Tiers: []billing.Tier{{
		ID: "pro", Name: "\u9ad8\u7ea7", DefaultDuration: 48 * time.Hour,
		Windows: []billing.QuotaWindow{{ID: "short", Name: "5 \u5c0f\u65f6", Period: 5 * time.Hour, Amount: "10"},
			{ID: "weekly", Name: "\u6bcf\u5468", Period: 7 * 24 * time.Hour, Amount: "35"}},
	}}}
	settings, err := runtimesettings.OpenWithDefaults(ctx, db, defaults)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	svc := billing.Service{DB: db, Currency: "CNY", Now: func() time.Time { return now }}
	if err := svc.EnsureCurrency(ctx); err != nil {
		t.Fatal(err)
	}
	return svc, settings, &now
}

func reserve(t *testing.T, svc billing.Service, at time.Time) (int64, error) {
	t.Helper()
	ctx := t.Context()
	var id int64
	err := svc.DB.Write(ctx, func(tx *ent.Tx) error {
		row, err := tx.RequestLog.Create().SetAccountID(accountID).SetAlias("model").SetProtocol("responses").
			SetCreatedAt(at.UnixMilli()).SetState("running").Save(ctx)
		if err != nil {
			return err
		}
		id = row.ID
		return svc.Reserve(ctx, tx, accountID, id, at.UnixMilli())
	})
	return id, err
}

func finish(t *testing.T, svc billing.Service, requestID int64, amount string) billing.Charge {
	t.Helper()
	ctx := t.Context()
	var charge billing.Charge
	if err := svc.DB.Write(ctx, func(tx *ent.Tx) error {
		var err error
		charge, err = svc.Settle(ctx, tx, requestID, amount, "CNY")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return charge
}

func update(t *testing.T, svc billing.Service, input billing.AccountUpdate) billing.Overview {
	t.Helper()
	value, err := svc.UpdateAccount(t.Context(), audit.Actor{}, accountID, input)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func overview(t *testing.T, svc billing.Service) billing.Overview {
	t.Helper()
	value, err := svc.Overview(t.Context(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
