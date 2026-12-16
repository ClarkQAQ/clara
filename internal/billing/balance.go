package billing

import (
	"cmp"
	"context"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/billingadjustment"
	"clara/internal/db/ent/billingcharge"
)

func applyDelta(ctx context.Context, tx *ent.Tx, account *ent.Account, delta *big.Int) error {
	if delta.Sign() == 0 {
		return nil
	}
	balance, err := parseAmount(account.BillingBalance)
	if err != nil {
		return err
	}
	account.BillingBalance = FormatAmount(balance.Add(balance, delta))
	if err := tx.Account.UpdateOneID(account.ID).SetBillingBalance(account.BillingBalance).Exec(ctx); err != nil {
		return err
	}
	if delta.Sign() < 0 {
		return markBalanceChanged(ctx, tx, account.ID)
	}
	return nil
}

func recordAdjustment(ctx context.Context, tx *ent.Tx, account *ent.Account, kind, ref, key, hash string, delta *big.Int, currency string, at int64) error {
	if err := applyDelta(ctx, tx, account, delta); err != nil {
		return err
	}
	return tx.BillingAdjustment.Create().SetAccountID(account.ID).SetIdempotencyKey(key).
		SetInputHash(hash).SetKind(kind).SetReference(ref).SetCurrency(currency).
		SetBalanceDelta(FormatAmount(delta)).SetBalanceAfter(account.BillingBalance).SetCreatedAt(at).Exec(ctx)
}

// credit applies the order's balance change under the lock held by its fulfillment transaction.
func credit(ctx context.Context, tx *ent.Tx, account *ent.Account, kind, ref, amount, currency string, at int64) error {
	delta, err := ParseAmount(amount)
	if err != nil || delta.Sign() <= 0 {
		return ErrInvalid
	}
	key := kind + ":" + ref
	return recordAdjustment(ctx, tx, account, kind, ref, key, FormatAmount(delta), delta, currency, at)
}

type BalanceEntry struct {
	AccountID, Kind, Delta, BalanceAfter, Reference, ModelAlias, Currency string
	CreatedAt, Quantity                                                   int64
	id                                                                    int64
}

// ID doubles as the pagination cursor. The two ledger sources have independent sequences.
func (e BalanceEntry) ID() string {
	source := "adjustment"
	if isCharge(e.Kind) {
		// Legacy cursors call the charge table "model".
		source = "model"
	}
	return strconv.FormatInt(e.CreatedAt, 10) + ":" + strconv.FormatInt(e.id, 10) + ":" + source
}

type BalanceFilter struct {
	AccountID, Kind, Cursor string
	From, Until             int64
}

const balancePageSize = 50

func parseBalanceCursor(cursor string) (int64, int64, bool, error) {
	if cursor == "" {
		return 0, 0, false, nil
	}
	at, tail, _ := strings.Cut(cursor, ":")
	id, source, _ := strings.Cut(tail, ":")
	timestamp, err := strconv.ParseInt(at, 10, 64)
	if err != nil || timestamp < 0 {
		return 0, 0, false, ErrInvalid
	}
	sequence, err := strconv.ParseInt(id, 10, 64)
	if err != nil || sequence <= 0 || source != "model" && source != "adjustment" {
		return 0, 0, false, ErrInvalid
	}
	return timestamp, sequence, source == "model", nil
}

func isCharge(kind string) bool {
	_, units := ToolUnit(kind)
	return kind == "model" || units > 0
}

// Both sources have independent sequences. At equal timestamps adjustments
// precede charges, then each source sorts by descending sequence.
func (s Service) BalanceEntries(ctx context.Context, f BalanceFilter) ([]BalanceEntry, string, error) {
	charges := isCharge(f.Kind)
	switch f.Kind {
	case "", "adjustment", "recharge", "redeem", "refund":
	default:
		if !charges {
			return nil, "", ErrInvalid
		}
	}
	at, id, afterCharge, err := parseBalanceCursor(f.Cursor)
	if err != nil || f.From < 0 || f.Until != 0 && f.Until <= f.From {
		return nil, "", ErrInvalid
	}
	var entries []BalanceEntry
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		a := tx.BillingAdjustment.Query().Where(billingadjustment.BalanceDeltaNEQ("0"), billingadjustment.CreatedAtGTE(f.From))
		m := tx.BillingCharge.Query().Where(billingcharge.BalanceAmountNEQ("0"), billingcharge.CreatedAtGTE(f.From))
		if f.AccountID != "" {
			a.Where(billingadjustment.AccountIDEQ(f.AccountID))
			m.Where(billingcharge.AccountIDEQ(f.AccountID))
		}
		if f.Until != 0 {
			a.Where(billingadjustment.CreatedAtLT(f.Until))
			m.Where(billingcharge.CreatedAtLT(f.Until))
		}
		if f.Cursor != "" {
			if afterCharge {
				a.Where(billingadjustment.CreatedAtLT(at))
				m.Where(billingcharge.Or(billingcharge.CreatedAtLT(at), billingcharge.And(billingcharge.CreatedAtEQ(at), billingcharge.IDLT(id))))
			} else {
				a.Where(billingadjustment.Or(billingadjustment.CreatedAtLT(at), billingadjustment.And(billingadjustment.CreatedAtEQ(at), billingadjustment.IDLT(id))))
				m.Where(billingcharge.CreatedAtLTE(at))
			}
		}
		if !charges {
			if f.Kind != "" {
				a.Where(billingadjustment.KindEQ(f.Kind))
			}
			rows, err := a.Order(ent.Desc(billingadjustment.FieldCreatedAt, billingadjustment.FieldID)).Limit(balancePageSize + 1).All(ctx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				ref := row.Reference
				if ref == "" {
					ref = row.IdempotencyKey
				}
				entries = append(entries, BalanceEntry{AccountID: row.AccountID, Kind: row.Kind, Delta: row.BalanceDelta, BalanceAfter: row.BalanceAfter, Reference: ref, Currency: row.Currency, CreatedAt: row.CreatedAt, id: row.ID})
			}
		}
		if f.Kind == "" || charges {
			if charges {
				m.Where(billingcharge.KindEQ(f.Kind))
			}
			rows, err := m.Order(ent.Desc(billingcharge.FieldCreatedAt, billingcharge.FieldID)).Limit(balancePageSize + 1).All(ctx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				entries = append(entries, BalanceEntry{AccountID: row.AccountID, Kind: row.Kind, Quantity: row.Quantity,
					Delta: "-" + row.BalanceAmount, BalanceAfter: row.BalanceAfter, Reference: strconv.FormatInt(row.ID, 10),
					ModelAlias: row.ModelAlias, Currency: row.Currency, CreatedAt: row.CreatedAt, id: row.ID})
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	slices.SortStableFunc(entries, func(a, b BalanceEntry) int { return cmp.Compare(b.CreatedAt, a.CreatedAt) })
	if len(entries) <= balancePageSize {
		return entries, "", nil
	}
	return entries[:balancePageSize], entries[balancePageSize-1].ID(), nil
}
