package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/billingadjustment"
	"clara/ent/cloud/billingsubscription"
	"clara/internal/apperror"
	"clara/internal/secret"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/containers/cloud/spec"
	"clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
)

const installationID = "clara"

type Service struct {
	Secrets    *secret.Box
	Origin     string
	Settings   *runtimesettings.Store
	HTTPClient *http.Client
	Debug      bool
	DB         *store.Store
	Currency   string
	Now        func() time.Time
}

type Overview struct {
	Containers   spec.Policy      `json:"containers,omitzero"`
	Rights       Rights           `json:"rights"`
	Currency     string           `json:"currency"`
	Balance      string           `json:"balance"`
	Subscription *Subscription    `json:"subscription,omitempty"`
	DefaultPlan  *Subscription    `json:"default_plan,omitempty"`
	Windows      []WindowOverview `json:"windows,omitempty"`
}

type Subscription struct {
	BalanceOnly     bool          `json:"balance_only"`
	ID              int64         `json:"id"`
	TierID          string        `json:"tier_id"`
	TierName        string        `json:"tier_name"`
	StartsAt        int64         `json:"starts_at"`
	EndsAt          int64         `json:"ends_at"`
	DefaultDuration time.Duration `json:"default_duration_ns"`
	Monthly         bool          `json:"monthly,omitzero"`
	Unlimited       bool          `json:"unlimited"`
	Active          bool          `json:"active"`
}

type WindowOverview struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Amount           string        `json:"amount"`
	Used             string        `json:"used"`
	Remaining        string        `json:"remaining"`
	RemainingPercent float64       `json:"remaining_percent"`
	ResetsAt         int64         `json:"resets_at,omitempty"`
	Period           time.Duration `json:"period_ns"`
	NextPeriod       time.Duration `json:"next_period_ns"`
}

type AccountUpdate struct {
	IdempotencyKey string
	BalanceDelta   string
	Operation      string
	TierID         string
	Duration       time.Duration
	Permanent      bool `json:",omitempty"`
	Monthly        bool `json:",omitempty"`
}

func (s Service) timeNow() int64 {
	if s.Now != nil {
		return s.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (s Service) EnsureCurrency(ctx context.Context) error {
	if s.Currency != "" && !currency.MatchString(s.Currency) {
		return ErrCurrency
	}
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.DB.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if err := ensureCatalog(ctx, tx); err != nil {
			return err
		}
		installation, err := tx.Installation.Get(ctx, installationID)
		if err != nil {
			return err
		}
		if installation.BillingCurrency == s.Currency {
			return nil
		}
		if installation.BillingCurrency != "" {
			return fmt.Errorf("%w (ledger currency: %s)", ErrCurrency, installation.BillingCurrency)
		}
		return tx.Installation.UpdateOneID(installationID).SetBillingCurrency(s.Currency).Exec(ctx)
	})
}

func (s Service) Overview(ctx context.Context, accountID string) (Overview, error) {
	var value Overview
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		account, err := tx.Account.Get(ctx, accountID)
		if err != nil {
			return err
		}
		value, err = s.overview(ctx, tx, account, s.timeNow())
		return err
	})
	return value, err
}

func (s Service) overview(ctx context.Context, tx *ent.Tx, account *ent.Account, at int64) (Overview, error) {
	settings, err := s.CatalogInTx(ctx, tx, false)
	if err != nil {
		return Overview{}, err
	}
	value := Overview{Currency: s.Currency, Balance: account.BillingBalance, Rights: settings.rights(nil)}
	sub, err := latestSubscription(ctx, tx, account.ID)
	if err != nil {
		return Overview{}, err
	}
	if sub != nil {
		value.Subscription = &Subscription{
			ID: sub.ID, TierID: sub.TierID, TierName: sub.TierName,
			StartsAt: sub.StartsAt, EndsAt: sub.EndsAt, DefaultDuration: durationFromMillis(sub.DefaultDurationMs),
			Monthly: sub.MonthlyTimezone != "", Unlimited: sub.Unlimited, Active: isSubscriptionActive(sub, at),
		}
	}
	var windows []*ent.BillingWindow
	plan := value.Subscription
	if plan != nil && plan.Active {
		value.Rights = settings.rights(sub)
		if !plan.Unlimited {
			windows, err = currentWindows(ctx, tx, sub.ID)
		}
	} else if tier, ok := settings.DefaultTier(); ok {
		plan = &Subscription{TierID: tier.ID, TierName: tier.Name, StartsAt: account.CreatedAt, Active: true, Unlimited: tier.Unlimited}
		value.DefaultPlan = plan
		windows, err = defaultWindows(ctx, tx, account, tier, at, false)
	} else {
		return value, nil
	}
	if err != nil {
		return Overview{}, err
	}
	if tier, ok := settings.tier(plan.TierID); ok {
		value.Containers = tier.Containers.Entitlement()
	}
	plan.BalanceOnly = !plan.Unlimited && len(windows) == 0
	for _, window := range windows {
		start, period := windowTime(window, at)
		used := window.Used
		if start != window.StartsAt {
			used = "0"
		}
		amount, available, err := amountsRemaining(window.Amount, used)
		if err != nil {
			return Overview{}, err
		}
		var percent float64
		if amount.Sign() > 0 {
			ratio := new(big.Rat).SetFrac(available, amount)
			percent, _ = ratio.Mul(ratio, big.NewRat(100, 1)).Float64()
		}
		resets := start + period
		if plan.EndsAt != noExpiration && resets >= plan.EndsAt {
			resets = 0
		}
		value.Windows = append(value.Windows, WindowOverview{
			ID: window.RuleID, Name: window.Name, Amount: window.Amount, Used: used,
			Remaining: FormatAmount(available), RemainingPercent: percent, ResetsAt: resets,
			Period: durationFromMillis(period), NextPeriod: durationFromMillis(window.NextPeriodMs),
		})
	}
	return value, nil
}

func (s Service) UpdateAccount(ctx context.Context, actor audit.Actor, accountID string, input AccountUpdate) (Overview, error) {
	if !currency.MatchString(s.Currency) {
		return Overview{}, ErrCurrency
	}
	delta, hash, err := normalizeUpdate(&input)
	if err != nil {
		return Overview{}, err
	}
	var result Overview
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.accountSettings(ctx, tx)
		if err != nil {
			return err
		}
		account, err := s.DB.LockAccount(ctx, tx, accountID)
		if err != nil {
			return err
		}
		at := s.timeNow()
		before, err := s.overview(ctx, tx, account, at)
		if err != nil {
			return err
		}
		old, err := tx.BillingAdjustment.Query().Where(
			billingadjustment.AccountIDEQ(accountID), billingadjustment.IdempotencyKeyEQ(input.IdempotencyKey),
		).Only(ctx)
		if err == nil {
			if old.InputHash != hash {
				return ErrConflict
			}
			result = before
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		tierID := input.TierID
		if input.Operation == "renew" && before.Subscription != nil {
			tierID = before.Subscription.TierID
		}
		if tier, ok := settings.tier(tierID); ok {
			if !validTierTerm(tier, input.Duration, input.Monthly, input.Permanent) {
				return ErrInvalid
			}
			if tier.PlanID != "" {
				input.Monthly, input.Permanent = tier.Monthly, tier.NoExpiration
			}
		}
		if err := updateSubscription(ctx, tx, accountID, settings, input, at); err != nil {
			return err
		}
		if err := s.updateContainers(ctx, tx, settings, accountID, input.Operation, at); err != nil {
			return err
		}
		if delta == nil {
			delta = new(big.Int)
		}
		if err := recordAdjustment(ctx, tx, account, "adjustment", input.IdempotencyKey, input.IdempotencyKey, hash, delta, s.Currency, at); err != nil {
			return err
		}
		result, err = s.overview(ctx, tx, account, at)
		if err != nil {
			return err
		}
		switch input.Operation {
		case "open", "change", "end":
			if err := clearRenewal(ctx, tx, accountID); err != nil {
				return err
			}
		case "renew":
			if err := syncRenewal(ctx, tx, accountID, result.Subscription.EndsAt); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, actor, "account.billing.update", accountID, before, result, input)
	})
	return result, err
}

func normalizeUpdate(input *AccountUpdate) (*big.Int, string, error) {
	var delta *big.Int
	if input.BalanceDelta != "" {
		var err error
		delta, err = ParseAmount(strings.TrimSpace(input.BalanceDelta))
		if err != nil {
			return nil, "", apperror.Wrap(ErrInvalid, "billing_adjustment_invalid", "Invalid balance adjustment amount", nil)
		}
		input.BalanceDelta = FormatAmount(delta)
	}
	if !stableID.MatchString(input.IdempotencyKey) || input.Duration != 0 && !validDuration(input.Duration) {
		return nil, "", ErrInvalid
	}
	if (input.Permanent || input.Monthly) && (input.Duration != 0 || input.Permanent && input.Monthly ||
		input.Operation != "open" && input.Operation != "change" && input.Operation != "renew") {
		return nil, "", ErrInvalid
	}
	switch input.Operation {
	case "":
		if input.TierID != "" || input.Duration != 0 || delta == nil || delta.Sign() == 0 {
			return nil, "", ErrInvalid
		}
	case "open", "change":
		if !stableID.MatchString(input.TierID) {
			return nil, "", ErrInvalid
		}
	case "renew":
		if input.TierID != "" {
			return nil, "", ErrInvalid
		}
	case "end":
		if input.TierID != "" || input.Duration != 0 {
			return nil, "", ErrInvalid
		}
	default:
		return nil, "", ErrInvalid
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, "", err
	}
	hash := sha256.Sum256(raw)
	return delta, hex.EncodeToString(hash[:]), nil
}

func latestSubscription(ctx context.Context, tx *ent.Tx, accountID string) (*ent.BillingSubscription, error) {
	row, err := tx.BillingSubscription.Query().Where(billingsubscription.AccountIDEQ(accountID), billingsubscription.IsDefaultEQ(false)).
		Order(ent.Desc(billingsubscription.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return row, err
}

func durationFromMillis(value int64) time.Duration { return time.Duration(value) * time.Millisecond }
