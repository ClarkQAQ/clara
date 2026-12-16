package billing

import (
	"context"
	"math/big"
	"slices"
	"time"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/billingsubscription"
	"clara/internal/db/ent/billingwindow"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/entstore"
)

const noExpiration int64 = 0

func isSubscriptionActive(sub *ent.BillingSubscription, at int64) bool {
	return sub != nil && !sub.IsDefault && sub.StartsAt <= at && (sub.EndsAt == noExpiration || at < sub.EndsAt)
}

func subscriptionActiveAt(at int64) predicate.BillingSubscription {
	return billingsubscription.And(billingsubscription.IsDefaultEQ(false), billingsubscription.StartsAtLTE(at),
		billingsubscription.Or(billingsubscription.EndsAtEQ(noExpiration), billingsubscription.EndsAtGT(at)))
}

func validTierTerm(tier Tier, duration time.Duration, monthly, permanent bool) bool {
	if duration == 0 && !monthly && !permanent {
		return true
	}
	if monthly || tier.Monthly || tier.PlanID != "" {
		return duration == 0 && monthly == tier.Monthly && permanent == tier.NoExpiration
	}
	return true
}

func updateSubscription(ctx context.Context, tx *ent.Tx, accountID string, settings Settings, input AccountUpdate, at int64) error {
	if input.Operation == "" {
		return nil
	}
	latest, err := latestSubscription(ctx, tx, accountID)
	if err != nil {
		return err
	}
	active := isSubscriptionActive(latest, at)
	duration := input.Duration.Milliseconds()
	switch input.Operation {
	case "open", "change":
		if active != (input.Operation == "change") {
			return ErrSubscription
		}
		if active && latest.TierID == input.TierID {
			return apperror.Wrap(ErrInvalid, "subscription_tier_unchanged", "Select a different subscription tier", nil)
		}
		tier, ok := settings.tier(input.TierID)
		if !ok || tier.Archived {
			return apperror.Wrap(ErrInvalid, "subscription_tier_not_found", "Subscription tier does not exist", nil)
		}
		if active {
			if err := tx.BillingSubscription.UpdateOneID(latest.ID).SetEndsAt(at).Exec(ctx); err != nil {
				return err
			}
		}
		if input.Permanent || input.Monthly {
			// A redemption code retains the term selected when it was issued.
			tier.NoExpiration, tier.Monthly, tier.DefaultDuration = input.Permanent, input.Monthly, 0
		}
		return startSubscription(ctx, tx, accountID, tier, at, duration)
	case "renew":
		if !active {
			return ErrSubscription
		}
		if latest.EndsAt == noExpiration {
			return apperror.Wrap(ErrSubscription, "subscription_no_expiration", "This subscription does not expire", nil)
		}
		if input.Permanent {
			return tx.BillingSubscription.UpdateOneID(latest.ID).SetEndsAt(noExpiration).
				SetMonthlyAnchor(0).SetMonthlyTimezone("").SetDefaultDurationMs(0).Exec(ctx)
		}
		if input.Monthly || latest.MonthlyTimezone != "" {
			if duration != 0 {
				return ErrInvalid
			}
			period, err := monthlyPeriod(ctx, tx, accountID, latest.EndsAt, latest)
			if err != nil {
				return err
			}
			if latest.MonthlyTimezone == "" {
				if err := clearRenewal(ctx, tx, accountID); err != nil {
					return err
				}
			}
			return tx.BillingSubscription.UpdateOneID(latest.ID).SetEndsAt(period.end).
				SetMonthlyAnchor(period.anchor).SetMonthlyTimezone(period.timezone).SetDefaultDurationMs(0).Exec(ctx)
		}
		if duration == 0 {
			duration = latest.DefaultDurationMs
		}
		return tx.BillingSubscription.UpdateOneID(latest.ID).SetEndsAt(latest.EndsAt + duration).Exec(ctx)
	case "end":
		if !active {
			return ErrSubscription
		}
		return tx.BillingSubscription.UpdateOneID(latest.ID).SetEndsAt(at).Exec(ctx)
	default:
		return ErrInvalid
	}
}

func startSubscription(ctx context.Context, tx *ent.Tx, accountID string, tier Tier, at, duration int64) error {
	defaultDuration := tier.DefaultDuration.Milliseconds()
	if tier.NoExpiration {
		defaultDuration = duration
	}
	if duration == 0 {
		duration = defaultDuration
	}
	endsAt := noExpiration
	var month billingMonth
	if tier.Monthly {
		var err error
		month, err = monthlyPeriod(ctx, tx, accountID, at, nil)
		if err != nil {
			return err
		}
		endsAt = month.end
	} else if duration > 0 {
		endsAt = at + duration
	}
	latest, err := tx.BillingSubscription.Create().SetAccountID(accountID).SetTierID(tier.ID).SetTierName(tier.Name).
		SetDefaultDurationMs(defaultDuration).SetMonthlyAnchor(month.anchor).SetMonthlyTimezone(month.timezone).
		SetUnlimited(tier.Unlimited).SetStartsAt(at).SetEndsAt(endsAt).Save(ctx)
	if err != nil {
		return err
	}
	return createWindows(ctx, tx, latest, tier, at)
}

// Default usage is scoped to the account and tier, even while another plan is active.
// Only reservations materialize the ledger, under the account lock.
func defaultWindows(ctx context.Context, tx *ent.Tx, account *ent.Account, tier Tier, at int64, reserve bool) ([]*ent.BillingWindow, error) {
	if len(tier.Windows) == 0 {
		return nil, nil
	}
	sub, err := tx.BillingSubscription.Query().Where(billingsubscription.AccountIDEQ(account.ID),
		billingsubscription.TierIDEQ(tier.ID), billingsubscription.IsDefaultEQ(true)).Only(ctx)
	if ent.IsNotFound(err) {
		if !reserve {
			windows := make([]*ent.BillingWindow, 0, len(tier.Windows))
			for _, rule := range tier.Windows {
				period := rule.Period.Milliseconds()
				windows = append(windows, &ent.BillingWindow{RuleID: rule.ID, Name: rule.Name, Amount: rule.Amount,
					StartsAt: account.CreatedAt, PeriodMs: period, NextPeriodMs: period, Used: "0"})
			}
			return windows, nil
		}
		sub, err = tx.BillingSubscription.Create().SetAccountID(account.ID).SetTierID(tier.ID).SetTierName(tier.Name).
			SetIsDefault(true).SetDefaultDurationMs(0).SetUnlimited(false).SetStartsAt(account.CreatedAt).SetEndsAt(noExpiration).Save(ctx)
		if err != nil {
			return nil, err
		}
		if err := createWindows(ctx, tx, sub, tier, at); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if reserve {
		return windowsAt(ctx, tx, sub.ID, at)
	}
	return currentWindows(ctx, tx, sub.ID)
}

func createWindows(ctx context.Context, tx *ent.Tx, sub *ent.BillingSubscription, tier Tier, at int64) error {
	for position, window := range tier.Windows {
		if err := addWindow(ctx, tx, sub, at, position, window); err != nil {
			return err
		}
	}
	return nil
}

func addWindow(ctx context.Context, tx *ent.Tx, sub *ent.BillingSubscription, at int64, position int, window QuotaWindow) error {
	period := window.Period.Milliseconds()
	if sub.IsDefault {
		at = sub.StartsAt + (at-sub.StartsAt)/period*period
	}
	return tx.BillingWindow.Create().SetSubscriptionID(sub.ID).SetRuleID(window.ID).SetName(window.Name).
		SetPosition(position).SetStartsAt(at).SetPeriodMs(period).SetNextPeriodMs(period).SetAmount(window.Amount).Exec(ctx)
}

func currentWindows(ctx context.Context, tx *ent.Tx, subscriptionID int64) ([]*ent.BillingWindow, error) {
	return tx.BillingWindow.Query().Where(billingwindow.SubscriptionIDEQ(subscriptionID), billingwindow.CurrentEQ(true)).
		Order(ent.Asc(billingwindow.FieldPosition)).All(ctx)
}

func windowTime(window *ent.BillingWindow, at int64) (start, period int64) {
	next := window.StartsAt + window.PeriodMs
	if at < next {
		return window.StartsAt, window.PeriodMs
	}
	period = window.NextPeriodMs
	return next + (at-next)/period*period, period
}

func materializeWindow(ctx context.Context, tx *ent.Tx, window *ent.BillingWindow, at int64) (*ent.BillingWindow, error) {
	start, period := windowTime(window, at)
	if start == window.StartsAt {
		return window, nil
	}
	if window.Current {
		if err := tx.BillingWindow.UpdateOneID(window.ID).SetCurrent(false).Exec(ctx); err != nil {
			return nil, err
		}
	}
	return tx.BillingWindow.Create().SetSubscriptionID(window.SubscriptionID).SetRuleID(window.RuleID).SetName(window.Name).
		SetPosition(window.Position).SetStartsAt(start).SetPeriodMs(period).SetNextPeriodMs(period).
		SetAmount(window.Amount).SetCurrent(window.Current).Save(ctx)
}

func windowsAt(ctx context.Context, tx *ent.Tx, subscriptionID, at int64) ([]*ent.BillingWindow, error) {
	windows, err := currentWindows(ctx, tx, subscriptionID)
	if err != nil {
		return nil, err
	}
	result := windows[:0]
	for _, window := range windows {
		if at < window.StartsAt {
			window, err = tx.BillingWindow.Query().Where(billingwindow.SubscriptionIDEQ(subscriptionID),
				billingwindow.RuleIDEQ(window.RuleID), billingwindow.StartsAtLTE(at)).
				Order(ent.Desc(billingwindow.FieldStartsAt)).First(ctx)
			if ent.IsNotFound(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		window, err = materializeWindow(ctx, tx, window, at)
		if err != nil {
			return nil, err
		}
		result = append(result, window)
	}
	return result, nil
}

func amountsRemaining(quota, used string) (amount, remaining *big.Int, err error) {
	amount, err = ParseAmount(quota)
	if err != nil {
		return nil, nil, err
	}
	spent, err := ParseAmount(used)
	if err != nil {
		return nil, nil, err
	}
	remaining = new(big.Int).Sub(amount, spent)
	if remaining.Sign() < 0 {
		remaining.SetInt64(0)
	}
	return amount, remaining, nil
}

func ApplySettings(ctx context.Context, db *entstore.Store, tx *ent.Tx, before, next Settings, now time.Time) error {
	var changed []string
	for _, tier := range next.Tiers {
		old, _ := before.tier(tier.ID)
		if old.Name != tier.Name || old.Unlimited != tier.Unlimited || !slices.Equal(old.Windows, tier.Windows) {
			changed = append(changed, tier.ID)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	at := now.UnixMilli()
	subs, err := tx.BillingSubscription.Query().Where(billingsubscription.TierIDIn(changed...),
		billingsubscription.Or(billingsubscription.IsDefaultEQ(true), subscriptionActiveAt(at))).
		Order(ent.Asc(billingsubscription.FieldAccountID)).All(ctx)
	if err != nil {
		return err
	}
	for _, sub := range subs {
		if _, err := db.LockAccount(ctx, tx, sub.AccountID); err != nil {
			if ent.IsNotFound(err) {
				continue
			}
			return err
		}
		tier, _ := next.tier(sub.TierID)
		if err := applyTier(ctx, tx, sub, tier, at); err != nil {
			return err
		}
	}
	return nil
}

func applyTier(ctx context.Context, tx *ent.Tx, sub *ent.BillingSubscription, tier Tier, at int64) error {
	if tier.Name != sub.TierName || tier.Unlimited != sub.Unlimited {
		if err := tx.BillingSubscription.UpdateOneID(sub.ID).SetTierName(tier.Name).SetUnlimited(tier.Unlimited).Exec(ctx); err != nil {
			return err
		}
	}
	windows, err := currentWindows(ctx, tx, sub.ID)
	if err != nil {
		return err
	}
	existing := make(map[string]*ent.BillingWindow, len(windows))
	for _, w := range windows {
		existing[w.RuleID] = w
	}
	for position, rule := range tier.Windows {
		w, ok := existing[rule.ID]
		if !ok {
			if err := addWindow(ctx, tx, sub, at, position, rule); err != nil {
				return err
			}
			continue
		}
		delete(existing, rule.ID)
		if w.Position == position && w.Name == rule.Name && w.Amount == rule.Amount && w.NextPeriodMs == rule.Period.Milliseconds() {
			continue
		}
		w, err = materializeWindow(ctx, tx, w, at)
		if err != nil {
			return err
		}
		if err := tx.BillingWindow.UpdateOneID(w.ID).SetName(rule.Name).SetPosition(position).
			SetAmount(rule.Amount).SetNextPeriodMs(rule.Period.Milliseconds()).Exec(ctx); err != nil {
			return err
		}
	}
	// Reservations made before the catalog edit still settle against their original window IDs.
	for _, w := range existing {
		if err := tx.BillingWindow.UpdateOneID(w.ID).SetCurrent(false).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
