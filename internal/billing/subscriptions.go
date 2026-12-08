package billing

import (
	"context"
	"math/big"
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
	return sub != nil && sub.StartsAt <= at && (sub.EndsAt == noExpiration || at < sub.EndsAt)
}

func subscriptionActiveAt(at int64) predicate.BillingSubscription {
	return billingsubscription.And(billingsubscription.StartsAtLTE(at),
		billingsubscription.Or(billingsubscription.EndsAtEQ(noExpiration), billingsubscription.EndsAtGT(at)))
}

// AssignDefault starts the configured tier in the account creation transaction.
func AssignDefault(ctx context.Context, tx *ent.Tx, settings Settings, accountID string, at int64) error {
	if settings.DefaultTierID == "" {
		return nil
	}
	tier, ok := settings.DefaultTier()
	if !ok {
		return errDefaultTierNotFound
	}
	return startSubscription(ctx, tx, accountID, tier, at, 0)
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
		if !ok {
			return apperror.Wrap(ErrInvalid, "subscription_tier_not_found", "Subscription tier does not exist", nil)
		}
		if active {
			if err := tx.BillingSubscription.UpdateOneID(latest.ID).SetEndsAt(at).Exec(ctx); err != nil {
				return err
			}
		}
		return startSubscription(ctx, tx, accountID, tier, at, duration)
	case "renew":
		if !active {
			return ErrSubscription
		}
		if latest.EndsAt == noExpiration {
			return apperror.Wrap(ErrSubscription, "subscription_no_expiration", "This subscription does not expire", nil)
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
	if duration > 0 {
		endsAt = at + duration
	}
	latest, err := tx.BillingSubscription.Create().SetAccountID(accountID).SetTierID(tier.ID).SetTierName(tier.Name).
		SetDefaultDurationMs(defaultDuration).SetUnlimited(tier.Unlimited).SetStartsAt(at).SetEndsAt(endsAt).Save(ctx)
	if err != nil {
		return err
	}
	for position, window := range tier.Windows {
		period := window.Period.Milliseconds()
		if err := tx.BillingWindow.Create().SetSubscriptionID(latest.ID).SetRuleID(window.ID).SetName(window.Name).
			SetPosition(position).SetStartsAt(at).SetPeriodMs(period).SetNextPeriodMs(period).SetAmount(window.Amount).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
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
	for i, window := range windows {
		if at < window.StartsAt {
			window, err = tx.BillingWindow.Query().Where(billingwindow.SubscriptionIDEQ(subscriptionID),
				billingwindow.RuleIDEQ(window.RuleID), billingwindow.StartsAtLTE(at)).
				Order(ent.Desc(billingwindow.FieldStartsAt)).First(ctx)
			if err != nil {
				return nil, err
			}
		}
		windows[i], err = materializeWindow(ctx, tx, window, at)
		if err != nil {
			return nil, err
		}
	}
	return windows, nil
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
	var tierIDs []string
	changes := make(map[string]map[string]QuotaWindow)
	for _, tier := range next.Tiers {
		oldTier, _ := before.tier(tier.ID)
		oldWindows := make(map[string]QuotaWindow, len(oldTier.Windows))
		for _, window := range oldTier.Windows {
			oldWindows[window.ID] = window
		}
		windows := make(map[string]QuotaWindow)
		for _, window := range tier.Windows {
			old := oldWindows[window.ID]
			if window.Amount != old.Amount || window.Period != old.Period {
				windows[window.ID] = window
			}
		}
		if len(windows) != 0 {
			tierIDs = append(tierIDs, tier.ID)
			changes[tier.ID] = windows
		}
	}
	if len(tierIDs) == 0 {
		return nil
	}
	at := now.UnixMilli()
	subscriptions, err := tx.BillingSubscription.Query().Where(billingsubscription.TierIDIn(tierIDs...),
		subscriptionActiveAt(at), billingsubscription.UnlimitedEQ(false)).
		Order(ent.Asc(billingsubscription.FieldAccountID)).All(ctx)
	if err != nil {
		return err
	}
	for _, sub := range subscriptions {
		if _, err := db.LockAccount(ctx, tx, sub.AccountID); err != nil {
			if ent.IsNotFound(err) {
				continue
			}
			return err
		}
		windows, err := currentWindows(ctx, tx, sub.ID)
		if err != nil {
			return err
		}
		for _, window := range windows {
			rule, ok := changes[sub.TierID][window.RuleID]
			if !ok {
				continue
			}
			window, err = materializeWindow(ctx, tx, window, at)
			if err != nil {
				return err
			}
			if err := tx.BillingWindow.UpdateOneID(window.ID).SetAmount(rule.Amount).
				SetNextPeriodMs(rule.Period.Milliseconds()).Exec(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}
