package billing

import (
	"context"
	"errors"
	"log/slog"
	"math/big"
	"time"

	"clara/internal/billing/payment"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	bo "clara/internal/db/ent/billingorder"
	bp "clara/internal/db/ent/billingpreference"
	"clara/pkg/util/id"
)

// Scheduled orders have been committed but have not reached the provider.
// Keeping these distinct lets the worker skip unexpired manual checkouts.
const scheduled = "scheduled"

func cancelAutomatic(ctx context.Context, tx *ent.Tx, accountID, kind string) error {
	rows, err := tx.BillingOrder.Query().Where(bo.AccountIDEQ(accountID), bo.KindEQ(kind),
		bo.StateIn(scheduled, payment.Processing)).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		o, err := readOrder(row)
		if err != nil {
			return err
		}
		if o.Automatic {
			o.State = payment.Canceled
			if err := saveOrder(ctx, tx, row, o, row.SubscriptionID); err != nil {
				return err
			}
		}
	}
	return nil
}

func markBalanceChanged(ctx context.Context, tx *ent.Tx, accountID string) error {
	return tx.BillingPreference.Update().Where(bp.AccountIDEQ(accountID), bp.TopupStatusEQ("enabled")).SetCheckBalance(true).Exec(ctx)
}

func clearRenewal(ctx context.Context, tx *ent.Tx, accountID string) error {
	count, err := tx.BillingPreference.Update().Where(bp.AccountIDEQ(accountID), bp.RenewalStatusNEQ("")).
		SetRenewalStatus("").SetSubscriptionID(0).SetOfferID("").SetRenewAt(0).SetRenewalPrice("").SetRenewalDurationMs(0).SetRenewalMonthly(false).Save(ctx)
	if err != nil || count == 0 {
		return err
	}
	return cancelAutomatic(ctx, tx, accountID, "subscription")
}

func syncRenewal(ctx context.Context, tx *ent.Tx, accountID string, endsAt int64) error {
	if endsAt == 0 {
		return clearRenewal(ctx, tx, accountID)
	}
	return tx.BillingPreference.Update().Where(bp.AccountIDEQ(accountID), bp.RenewalStatusEQ("enabled")).SetRenewAt(endsAt).Exec(ctx)
}

type Options struct {
	Section                                              string
	AutoRenew, AutoTopup                                 bool
	OfferID, Threshold, Target, DebugResult, DebugRefund string
}

func (s Service) Preferences(ctx context.Context, account string) (*ent.BillingPreference, error) {
	p, err := s.DB.BillingPreference.Query().Where(bp.AccountIDEQ(account)).Only(ctx)
	if ent.IsNotFound(err) {
		return &ent.BillingPreference{AccountID: account, DebugResult: payment.Succeeded, DebugRefund: payment.Succeeded}, nil
	}
	return p, err
}

func (s Service) Configure(ctx context.Context, account string, input Options) (*ent.BillingPreference, error) {
	renew := input.Section == "" || input.Section == "renew"
	topup := input.Section == "" || input.Section == "topup"
	debug := input.Section == "" || input.Section == "debug"
	if !renew && !topup && !debug {
		return nil, ErrInvalid
	}
	if (renew && input.AutoRenew || topup && input.AutoTopup) && !s.Debug {
		return nil, ErrPayment
	}
	if debug {
		switch input.DebugResult {
		case "", payment.Succeeded, payment.Failed, payment.Processing:
		default:
			return nil, ErrInvalid
		}
		switch input.DebugRefund {
		case "", payment.Succeeded, payment.Failed, payment.Pending:
		default:
			return nil, ErrInvalid
		}
	}
	var result *ent.BillingPreference
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		var settings Settings
		if renew && input.AutoRenew {
			var err error
			settings, err = s.accountSettings(ctx, tx)
			if err != nil {
				return err
			}
		}
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		old, err := tx.BillingPreference.Query().Where(bp.AccountIDEQ(account)).Only(ctx)
		if ent.IsNotFound(err) {
			old, err = tx.BillingPreference.Create().SetAccountID(account).Save(ctx)
		}
		if err != nil {
			return err
		}
		q := tx.BillingPreference.UpdateOneID(old.ID)
		if debug {
			if input.DebugResult != "" {
				q.SetDebugResult(input.DebugResult)
			}
			if input.DebugRefund != "" {
				q.SetDebugRefund(input.DebugRefund)
			}
		}
		if renew {
			if err := s.configureRenewal(ctx, tx, settings, old, q, input); err != nil {
				return err
			}
		}
		if topup {
			if err := configureTopup(ctx, tx, old, q, input); err != nil {
				return err
			}
		}
		result, err = q.Save(ctx)
		return err
	})
	return result, err
}

func enabled(status string) bool { return status == "enabled" || status == payment.Processing }

func (s Service) configureRenewal(ctx context.Context, tx *ent.Tx, settings Settings, old *ent.BillingPreference, q *ent.BillingPreferenceUpdateOne, input Options) error {
	if !input.AutoRenew {
		if input.Section == "" && !enabled(old.RenewalStatus) {
			return nil
		}
		q.SetRenewalStatus("").SetSubscriptionID(0).SetOfferID("").SetRenewAt(0).SetRenewalPrice("").SetRenewalDurationMs(0).SetRenewalMonthly(false)
	} else {
		// Keep the agreed price and term, even if an unrelated edit echoed these options.
		if enabled(old.RenewalStatus) && old.OfferID == input.OfferID {
			return nil
		}
		sub, err := latestSubscription(ctx, tx, old.AccountID)
		if err != nil {
			return err
		}
		if !isSubscriptionActive(sub, s.timeNow()) || sub.EndsAt == 0 {
			return ErrSubscription
		}
		tier, _ := settings.tier(sub.TierID)
		offer, ok := saleOffer(tier, input.OfferID)
		if !ok || offer.NoExpiration || offer.Monthly != (sub.MonthlyTimezone != "") {
			return ErrOffer
		}
		q.SetRenewalStatus("enabled").SetSubscriptionID(sub.ID).SetOfferID(offer.ID).
			SetRenewalPrice(offer.Price).SetRenewalDurationMs(offer.Duration.Milliseconds()).SetRenewalMonthly(offer.Monthly).SetRenewAt(sub.EndsAt)
	}
	if old.RenewalStatus == payment.Processing {
		return cancelAutomatic(ctx, tx, old.AccountID, "subscription")
	}
	return nil
}

func configureTopup(ctx context.Context, tx *ent.Tx, old *ent.BillingPreference, q *ent.BillingPreferenceUpdateOne, input Options) error {
	if !input.AutoTopup {
		if input.Section == "" && !enabled(old.TopupStatus) {
			return nil
		}
		q.SetTopupStatus("").SetThreshold("").SetTarget("").SetCheckBalance(false)
	} else {
		threshold, e1 := ParseAmount(input.Threshold)
		target, e2 := ParseAmount(input.Target)
		if e1 != nil || e2 != nil || threshold.Sign() < 0 || threshold.Cmp(target) >= 0 {
			return ErrInvalid
		}
		low, high := FormatAmount(threshold), FormatAmount(target)
		if enabled(old.TopupStatus) && old.Threshold == low && old.Target == high {
			return nil
		}
		q.SetTopupStatus("enabled").SetThreshold(low).SetTarget(high).SetCheckBalance(true)
	}
	if old.TopupStatus == payment.Processing {
		return cancelAutomatic(ctx, tx, old.AccountID, "recharge")
	}
	return nil
}

func automaticValid(ctx context.Context, tx *ent.Tx, owner *ent.Account, settings Settings, o Order) (bool, error) {
	pref, err := tx.BillingPreference.Query().Where(bp.AccountIDEQ(owner.ID)).Only(ctx)
	if err != nil {
		return false, err
	}
	if owner.Disabled {
		return false, nil
	}
	if o.Kind == "subscription" {
		sub, err := latestSubscription(ctx, tx, owner.ID)
		if err != nil {
			return false, err
		}
		tier, _ := settings.tier(o.Tier.ID)
		offer, ok := saleOffer(tier, pref.OfferID)
		return ok && !offer.NoExpiration && sub != nil && pref.SubscriptionID == sub.ID && sub.TierID == o.Tier.ID && sub.EndsAt == o.StartsAt &&
			pref.RenewalStatus == payment.Processing && offer.ID == o.Purchase.OfferID &&
			offer.Price == o.Price && offer.Duration == o.Duration && offer.Monthly == o.Monthly, nil
	}
	if pref.TopupStatus != payment.Processing {
		return false, nil
	}
	delta, err := topupAmount(pref, owner.BillingBalance)
	return delta == o.Amount, err
}

func topupAmount(pref *ent.BillingPreference, balance string) (string, error) {
	threshold, err := parseAmount(pref.Threshold)
	if err != nil {
		return "", err
	}
	target, err := parseAmount(pref.Target)
	if err != nil {
		return "", err
	}
	current, err := parseAmount(balance)
	if err != nil {
		return "", err
	}
	if current.Cmp(threshold) >= 0 {
		return "", nil
	}
	return FormatAmount(new(big.Int).Sub(target, current)), nil
}

func updateAutomatic(ctx context.Context, tx *ent.Tx, o Order, subID int64) error {
	state := o.State
	if state == payment.Succeeded || state == payment.Canceled {
		state = "enabled"
	}
	q := tx.BillingPreference.Update().Where(bp.AccountIDEQ(o.AccountID))
	if o.Kind == "subscription" {
		q.Where(bp.RenewalStatusEQ(payment.Processing))
		if o.State == payment.Succeeded {
			q.SetSubscriptionID(subID).SetRenewAt(o.EndsAt)
		} else if o.State == payment.Canceled {
			state = "paused"
		}
		return q.SetRenewalStatus(state).Exec(ctx)
	}
	return q.Where(bp.TopupStatusEQ(payment.Processing)).SetTopupStatus(state).SetCheckBalance(state == "enabled").Exec(ctx)
}

// Persist an automatic order before contacting the provider. A pending order
// and its processing preference survive shutdown and are reconciled together.
func (s Service) schedule(ctx context.Context, account string) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.accountSettings(ctx, tx)
		if err != nil {
			return err
		}
		owner, err := s.DB.LockAccount(ctx, tx, account)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		pref, err := tx.BillingPreference.Query().Where(bp.AccountIDEQ(account)).Only(ctx)
		if err != nil {
			return err
		}
		at := s.timeNow()
		update := tx.BillingPreference.UpdateOneID(pref.ID)
		var purchase Purchase
		if pref.RenewAt > 0 && pref.RenewAt <= at {
			sub, err := latestSubscription(ctx, tx, account)
			if err != nil {
				return err
			}
			update.SetRenewAt(0)
			if sub == nil || sub.ID != pref.SubscriptionID || sub.EndsAt != pref.RenewAt || owner.Disabled {
				return update.SetRenewalStatus("paused").Exec(ctx)
			}
			tier, _ := settings.tier(sub.TierID)
			offer, ok := saleOffer(tier, pref.OfferID)
			if !ok || offer.NoExpiration || offer.Price != pref.RenewalPrice || offer.Monthly != pref.RenewalMonthly ||
				offer.Duration.Milliseconds() != pref.RenewalDurationMs {
				return update.SetRenewalStatus("paused").Exec(ctx)
			}
			purchase = Purchase{TierID: tier.ID, OfferID: offer.ID}
			update.SetRenewalStatus(payment.Processing)
		} else if pref.CheckBalance {
			update.SetCheckBalance(false)
			if owner.Disabled {
				return update.SetTopupStatus("paused").Exec(ctx)
			}
			amount, err := topupAmount(pref, owner.BillingBalance)
			if err != nil {
				return err
			}
			if amount == "" {
				return update.Exec(ctx)
			}
			purchase = Purchase{Amount: amount}
			update.SetTopupStatus(payment.Processing)
		} else {
			return nil
		}
		o, err := s.quote(ctx, tx, settings, account, purchase, at, at, automaticQuote)
		if err != nil {
			return err
		}
		o.Automatic = true
		if o.Kind == "subscription" && o.EndsAt <= at {
			return update.SetRenewalStatus("paused").Exec(ctx)
		}
		o.Provider = payment.Debug
		if err := s.insertOrder(ctx, tx, owner, settings, &o, id.New("automatic"), at); err != nil {
			return err
		}
		return update.Exec(ctx)
	})
}

func (s Service) Reconcile(ctx context.Context) error {
	now := s.timeNow()
	var err error
	if s.Debug {
		err = s.scheduleDue(ctx, now)
	}
	return errors.Join(err, s.processOrders(ctx, now, ""))
}

const reconcileBatch = 100

func (s Service) scheduleDue(ctx context.Context, now int64) error {
	var cursor int64
	var firstError error
	for {
		prefs, err := s.DB.BillingPreference.Query().Where(bp.IDGT(cursor), bp.Or(bp.CheckBalanceEQ(true),
			bp.And(bp.RenewAtGT(0), bp.RenewAtLTE(now)))).Order(ent.Asc(bp.FieldID)).Limit(reconcileBatch).All(ctx)
		if err != nil {
			return err
		}
		for _, pref := range prefs {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			cursor = pref.ID
			if err := s.schedule(ctx, pref.AccountID); err != nil && firstError == nil {
				firstError = err
			}
		}
		if len(prefs) < reconcileBatch {
			return firstError
		}
	}
}

func (s Service) SettleBeforeDelete(ctx context.Context, accountID string) error {
	return s.processOrders(ctx, s.timeNow(), accountID)
}

func (s Service) processOrders(ctx context.Context, now int64, deleting string) error {
	var cursor int64
	var firstError error
	for {
		q := s.DB.BillingOrder.Query().Where(bo.IDGT(cursor))
		switch {
		case deleting != "":
			q.Where(bo.AccountIDEQ(deleting), bo.Or(bo.PaymentOpenEQ(true), bo.RefundStateEQ(payment.Pending), bo.StateIn(payment.Pending, payment.Processing, scheduled)))
		case s.Debug:
			q.Where(bo.Or(bo.PaymentOpenEQ(true), bo.StateEQ(scheduled),
				bo.And(bo.StateIn(payment.Pending, payment.Processing), bo.ExpiresAtLTE(now)),
				bo.And(bo.RefundStateEQ(payment.Pending), bo.Not(bo.HasAccountWith(account.HasBillingPreferencesWith(bp.DebugRefundEQ(payment.Pending)))))))
		default:
			q.Where(bo.PaymentOpenEQ(true))
		}
		rows, err := q.Order(ent.Asc(bo.FieldID)).Limit(reconcileBatch).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			cursor = row.ID
			if err := s.processOrder(ctx, row, now, deleting != ""); err != nil && firstError == nil {
				firstError = err
			}
		}
		if len(rows) < reconcileBatch {
			return firstError
		}
	}
}

func (s Service) processOrder(ctx context.Context, row *ent.BillingOrder, now int64, deleting bool) error {
	o, err := readOrder(row)
	if err != nil {
		return err
	}
	switch {
	case o.RefundState == payment.Pending:
		_, err = s.finishRefunds(ctx, o)
	case o.Provider == payment.AlipayVibePay:
		if deleting {
			_, err = s.ManagePayment(ctx, o.AccountID, o.Number, "cancel")
		} else {
			_, err = s.checkPayment(ctx, o, false)
		}
	case deleting:
		_, err = s.settlePayment(ctx, o.AccountID, payment.Debug, payment.Result{ID: o.Number, State: payment.Canceled})
	case o.ExpiresAt <= now:
		_, err = s.settlePayment(ctx, o.AccountID, payment.Debug, payment.Result{ID: o.Number, State: payment.Expired})
	case o.Automatic && o.State == payment.Pending:
		pref, err := s.Preferences(ctx, o.AccountID)
		if err != nil {
			return err
		}
		result, err := (payment.Simulator{Outcome: pref.DebugResult}).Create(ctx, o.request())
		if err != nil {
			return err
		}
		_, err = s.settlePayment(ctx, o.AccountID, payment.Debug, result)
		return err
	}
	return err
}

func (s Service) Run(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.Reconcile(ctx); err != nil && ctx.Err() == nil {
			log.ErrorContext(ctx, "billing reconciliation failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
