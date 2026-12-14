package billing

import (
	"context"
	"encoding/json"
	"strings"

	"clara/internal/billing/payment"
	"clara/internal/db/ent"
	bo "clara/internal/db/ent/billingorder"
	rc "clara/internal/db/ent/redemptioncode"
	"clara/internal/id"
)

type OrderFilter struct {
	AccountID, Kind, State, Code, Number string
	Before                               int64
	ExcludeRedemptions                   bool
}

func (s Service) ListOrders(ctx context.Context, filter OrderFilter) ([]Order, int64, error) {
	q := s.DB.BillingOrder.Query()
	if filter.AccountID != "" {
		q.Where(bo.AccountIDEQ(filter.AccountID))
	}
	if filter.Kind != "" {
		q.Where(bo.KindEQ(filter.Kind))
	}
	if filter.ExcludeRedemptions {
		q.Where(bo.KindNEQ("redeem"))
	}
	if filter.State == payment.Pending {
		q.Where(bo.StateIn(payment.Pending, scheduled))
	} else if filter.State != "" {
		q.Where(bo.StateEQ(filter.State))
	}
	if filter.Code != "" {
		q.Where(bo.CodeEQ(normalizeCode(filter.Code)))
	}
	if filter.Number != "" {
		q.Where(bo.NumberEQ(strings.TrimSpace(filter.Number)))
	}
	if filter.Before != 0 {
		q.Where(bo.IDLT(filter.Before))
	}
	rows, err := q.Order(ent.Desc(bo.FieldID)).Limit(pageSize + 1).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	var next int64
	if len(rows) > pageSize {
		next = rows[pageSize-1].ID
		rows = rows[:pageSize]
	}
	result := make([]Order, 0, len(rows))
	for _, row := range rows {
		o, err := readOrder(row)
		if err != nil {
			return nil, 0, err
		}
		result = append(result, o)
	}
	return result, next, nil
}

func (s Service) Place(ctx context.Context, account string, p Purchase, token, key, provider string) (Order, error) {
	if !stableID.MatchString(key) {
		return Order{}, ErrInvalid
	}
	p.Code = normalizeCode(p.Code)
	var o Order
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.accountSettings(ctx, tx)
		if err != nil {
			return err
		}
		owner, err := s.DB.LockAccount(ctx, tx, account)
		if err != nil {
			return err
		}
		old, err := tx.BillingOrder.Query().Where(bo.AccountIDEQ(account), bo.IdempotencyKeyEQ(key)).Only(ctx)
		if err == nil {
			o, err = readOrder(old)
			if err != nil {
				return err
			}
			if o.Purchase != p || o.Provider != provider {
				return ErrConflict
			}
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		now := s.timeNow()
		at, err := quoteTime(token, now)
		if err != nil {
			return err
		}
		o, err = s.quote(ctx, tx, settings, account, p, at, now, true)
		if err != nil {
			return err
		}
		if token != o.token() || o.ExpiresAt <= now {
			return ErrQuote
		}
		if o.Due != "0" {
			if provider != payment.Debug || !s.Debug {
				return ErrPayment
			}
			o.Provider = provider
		} else if provider != "" {
			return ErrInvalid
		}
		return s.insertOrder(ctx, tx, owner, settings, &o, key, now)
	})
	if err != nil {
		return Order{}, err
	}
	if o.State == payment.Pending {
		_, err = s.provider("", "").Create(ctx, o.request())
		if err != nil {
			return o, err
		}
	}
	return s.finishRefunds(ctx, o)
}

func (o Order) request() payment.Request {
	return payment.Request{ID: o.Number, AccountID: o.AccountID, Currency: o.Currency, Amount: o.Due, Automatic: o.Automatic}
}

func (s Service) provider(outcome, refund string) payment.Provider {
	return payment.Simulator{Outcome: outcome, RefundOutcome: refund}
}

func (s Service) insertOrder(ctx context.Context, tx *ent.Tx, owner *ent.Account, settings Settings, o *Order, key string, at int64) error {
	o.Number = id.New("order")
	o.State = payment.Pending
	var subID int64
	if o.Due == "0" {
		if o.Kind == "redeem" {
			if err := tx.RedemptionCode.Update().Where(rc.CodeEQ(o.Purchase.Code)).AddUsed(1).Exec(ctx); err != nil {
				return err
			}
		}
		var err error
		subID, err = s.fulfill(ctx, tx, owner, settings, o, at)
		if err != nil {
			return err
		}
	}
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	state := o.State
	if o.Automatic && state == payment.Pending {
		state = scheduled
	}
	return tx.BillingOrder.Create().SetNumber(o.Number).SetAccountID(owner.ID).SetIdempotencyKey(key).
		SetKind(o.Kind).SetCode(o.Purchase.Code).SetState(state).SetRefundState(o.RefundState).
		SetSubscriptionID(subID).SetCreatedAt(at).SetExpiresAt(o.ExpiresAt).SetSnapshot(data).Exec(ctx)
}

func (s Service) fulfill(ctx context.Context, tx *ent.Tx, owner *ent.Account, settings Settings, o *Order, at int64) (int64, error) {
	o.State = payment.Succeeded
	if o.Amount != "" {
		return 0, credit(ctx, tx, owner, o.Kind, o.Number, o.Amount, o.Currency, at)
	}
	if o.Automatic && o.Kind == "subscription" {
		sub, err := latestSubscription(ctx, tx, owner.ID)
		if err != nil {
			return 0, err
		}
		tier, ok := settings.tier(o.Tier.ID)
		if !ok || sub == nil || sub.TierID != tier.ID || sub.EndsAt == 0 || sub.EndsAt > at {
			return 0, ErrSubscription
		}
		if err := applyTier(ctx, tx, sub, tier, at); err != nil {
			return 0, err
		}
		o.Tier = tier
		o.Operation = "renew"
		o.StartsAt = at
		o.EndsAt = at + o.Duration.Milliseconds()
		o.Funds = []Allocation{{PaymentID: o.Number, Amount: o.Due}}
		return sub.ID, tx.BillingSubscription.UpdateOneID(sub.ID).SetEndsAt(o.EndsAt).Exec(ctx)
	}
	if o.Operation != "renew" {
		o.StartsAt = at
	}
	if o.Duration > 0 {
		o.EndsAt = o.StartsAt + o.Duration.Milliseconds()
	}
	if o.Due != "0" {
		o.Funds = append(o.Funds, Allocation{PaymentID: o.Number, Amount: o.Due})
	}
	input := AccountUpdate{Operation: o.Operation, TierID: o.Tier.ID, Duration: o.Duration, Permanent: o.Duration == 0}
	if err := updateSubscription(ctx, tx, owner.ID, settings, input, at); err != nil {
		return 0, err
	}
	current, err := latestSubscription(ctx, tx, owner.ID)
	if err != nil {
		return 0, err
	}
	if o.Operation == "renew" {
		err = syncRenewal(ctx, tx, owner.ID, current.EndsAt)
	} else if !o.Automatic {
		err = clearRenewal(ctx, tx, owner.ID)
	}
	if len(o.Refunds) > 0 {
		o.RefundState = payment.Pending
	}
	return current.ID, err
}

func saveOrder(ctx context.Context, tx *ent.Tx, row *ent.BillingOrder, o Order, subID int64) error {
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return tx.BillingOrder.UpdateOneID(row.ID).SetState(o.State).SetRefundState(o.RefundState).SetSubscriptionID(subID).SetSnapshot(data).Exec(ctx)
}

func (s Service) ResolveDebug(ctx context.Context, account, number, outcome string) (Order, error) {
	if !s.Debug {
		return Order{}, ErrPayment
	}
	switch outcome {
	case payment.Succeeded, payment.Failed, payment.Canceled, payment.Processing:
	default:
		return Order{}, ErrInvalid
	}
	simulator := s.provider(outcome, "")
	result, err := simulator.Query(ctx, number)
	if outcome == payment.Canceled {
		result, err = simulator.Cancel(ctx, number)
	}
	if err != nil {
		return Order{}, err
	}
	return s.settlePayment(ctx, account, result)
}

// The account lock serializes payment acknowledgement, entitlement grants,
// competing checkouts and the corresponding balance entry.
func (s Service) settlePayment(ctx context.Context, account string, result payment.Result) (Order, error) {
	var o Order
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.accountSettings(ctx, tx)
		if err != nil {
			return err
		}
		owner, err := s.DB.LockAccount(ctx, tx, account)
		if err != nil {
			return err
		}
		row, err := tx.BillingOrder.Query().Where(bo.NumberEQ(result.ID), bo.AccountIDEQ(account)).Only(ctx)
		if err != nil {
			return err
		}
		o, err = readOrder(row)
		if err != nil {
			return err
		}
		if o.Provider != payment.Debug {
			return ErrPayment
		}
		if o.State != payment.Pending && o.State != payment.Processing {
			return nil
		}
		now := s.timeNow()
		o.State = result.State
		if now >= o.ExpiresAt || settings.Revision != o.Revision && !o.Automatic {
			o.State = payment.Expired
		}
		if o.Tier.ID != "" {
			sub, err := latestSubscription(ctx, tx, account)
			if err != nil {
				return err
			}
			if isSubscriptionActive(sub, now) {
				if sub.ID != o.PreviousID || sub.EndsAt != o.PreviousEnd {
					o.State = payment.Expired
				}
			} else if o.PreviousID != 0 {
				o.State = payment.Expired
			}
		}
		if o.Automatic {
			valid, err := automaticValid(ctx, tx, owner, settings, o)
			if err != nil {
				return err
			}
			if !valid {
				o.State = payment.Canceled
			}
		}
		var subID int64
		if o.State == payment.Succeeded {
			subID, err = s.fulfill(ctx, tx, owner, settings, &o, now)
			if err != nil {
				return err
			}
		}
		if o.Automatic {
			if err := updateAutomatic(ctx, tx, o, subID); err != nil {
				return err
			}
		}
		return saveOrder(ctx, tx, row, o, subID)
	})
	if err != nil {
		return Order{}, err
	}
	return s.finishRefunds(ctx, o)
}
