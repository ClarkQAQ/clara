package billing

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
	"time"

	ent "clara/ent/cloud"
	bo "clara/ent/cloud/billingorder"
	"clara/internal/apperror"
	"clara/internal/selected/billing/cloud/payment"
)

var (
	ErrQuote   = apperror.Wrap(ErrInvalid, "billing_quote_changed", "The quote changed or expired", nil)
	ErrPayment = apperror.Wrap(ErrInvalid, "payment_unavailable", "The payment provider is unavailable", nil)
	ErrOffer   = apperror.Wrap(ErrInvalid, "billing_offer_unavailable", "The selected offer is unavailable", nil)
	quoteKey   = []byte(rand.Text())
)

type Purchase struct{ TierID, OfferID, TopupID, Amount, Code string }
type Allocation struct {
	PaymentID, Amount, State      string
	OriginalAmount, BalanceAmount string
	AttemptedAt                   int64
}

type quoteMode int

const (
	previewQuote quoteMode = iota
	placeQuote
	automaticQuote
)

type Order struct {
	ApplicationID, ApplicationName, Transaction        string
	PaidAt, LastRefundAt                               int64
	Sandbox, CancelRequested                           bool
	RedirectURL                                        string          `json:"-"`
	Methods                                            []PaymentMethod `json:"-"`
	Number, AccountID, Kind, State, Currency, Provider string
	Purchase                                           Purchase
	Tier                                               Tier
	Duration                                           time.Duration
	Monthly                                            bool
	Operation                                          string
	Price, Amount, Credit, Due, Refund, RefundState    string
	Funds, Refunds                                     []Allocation
	CreatedAt, ExpiresAt, StartsAt, EndsAt             int64
	Automatic                                          bool
	PreviousID, PreviousEnd, Revision                  int64
}

func readOrder(row *ent.BillingOrder) (Order, error) {
	var o Order
	if err := json.Unmarshal(row.Snapshot, &o); err != nil {
		return o, err
	}
	o.State = row.State
	if o.State == scheduled {
		o.State = payment.Pending
	}
	return o, nil
}

func (o Order) token(app *ent.PaymentApplication) string {
	// A sandbox preview must never silently become a production charge.
	if app != nil {
		o.ApplicationID = app.ID
	}
	// The payment revision covers the tier's terms independently of its presentation.
	o.Tier = Tier{ID: o.Tier.ID}
	data, _ := json.Marshal(o)
	h := hmac.New(sha256.New, quoteKey)
	h.Write(data)
	return strconv.FormatInt(o.CreatedAt, 10) + "." + hex.EncodeToString(h.Sum(nil))
}

func (s Service) Preview(ctx context.Context, account string, p Purchase) (Order, string, error) {
	var quote Order
	var app *ent.PaymentApplication
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		settings, err := loadCatalog(ctx, tx)
		if err != nil {
			return err
		}
		at := s.timeNow()
		quote, err = s.quote(ctx, tx, settings, account, p, at, at, previewQuote)
		if err != nil {
			return err
		}
		app, err = s.paymentMethods(ctx, tx, &quote, at)
		return err
	})
	if err != nil {
		return Order{}, "", err
	}
	return quote, quote.token(app), nil
}

func saleOffer(t Tier, id string) (Offer, bool) {
	if !t.Archived && t.Published {
		for _, v := range t.Offers {
			if v.ID == id {
				return v, true
			}
		}
	}
	return Offer{}, false
}

func (s Service) quote(ctx context.Context, tx *ent.Tx, settings Settings, account string, p Purchase, at, now int64, mode quoteMode) (Order, error) {
	if !currency.MatchString(s.Currency) {
		return Order{}, ErrCurrency
	}
	p.Code = normalizeCode(p.Code)
	o := Order{
		AccountID: account, Purchase: p, Currency: s.Currency, Revision: settings.PaymentRevision(),
		Price: "0", Due: "0", Credit: "0", Refund: "0",
		CreatedAt: at, ExpiresAt: at + 15*time.Minute.Milliseconds(),
	}
	switch {
	case p.Code != "":
		if p != (Purchase{Code: p.Code}) {
			return o, ErrInvalid
		}
		code, err := s.redeemable(ctx, tx, account, p.Code, now, mode == placeQuote)
		if err != nil {
			return o, err
		}
		o.Kind = "redeem"
		if code.ExpiresAt > 0 {
			o.ExpiresAt = min(o.ExpiresAt, code.ExpiresAt)
		}
		if code.Amount != "" {
			o.Amount = code.Amount
			return o, nil
		}
		var ok bool
		o.Tier, ok = settings.tier(code.TierID)
		if !ok || o.Tier.Archived {
			return o, ErrOffer
		}
		o.Duration = durationFromMillis(code.DurationMs)
		o.Monthly = code.Monthly
	case p.TierID != "" && p.OfferID != "" && p.Amount == "" && p.TopupID == "":
		o.Kind = "subscription"
		o.Tier, _ = settings.tier(p.TierID)
		offer, ok := saleOffer(o.Tier, p.OfferID)
		if !ok {
			return o, ErrOffer
		}
		o.Duration = offer.Duration
		o.Monthly = offer.Monthly
		o.Price = offer.Price
		o.Due = offer.Price
	case p.TopupID != "" && p == (Purchase{TopupID: p.TopupID}):
		for _, item := range settings.Topups {
			if item.ID == p.TopupID {
				o.Kind = "recharge"
				o.Price = item.Price
				o.Amount = item.Amount
				o.Due = item.Price
				return o, nil
			}
		}
		return o, ErrOffer
	case p.Amount != "" && p == (Purchase{Amount: p.Amount}):
		amount, err := ParseAmount(p.Amount)
		if err != nil || amount.Sign() <= 0 {
			return o, ErrInvalid
		}
		o.Kind = "recharge"
		o.Price = FormatAmount(amount)
		o.Amount = o.Price
		o.Due = o.Price
		return o, nil
	default:
		return o, ErrInvalid
	}
	sub, err := latestSubscription(ctx, tx, account)
	if err != nil {
		return o, err
	}
	o.Operation = "open"
	o.StartsAt = at
	if mode == automaticQuote {
		if sub == nil || sub.TierID != o.Tier.ID || sub.EndsAt == noExpiration {
			return o, ErrSubscription
		}
		o.Operation = "renew"
		o.StartsAt = sub.EndsAt
	} else if isSubscriptionActive(sub, at) {
		o.PreviousID = sub.ID
		o.PreviousEnd = sub.EndsAt
		if sub.EndsAt > 0 {
			o.ExpiresAt = min(o.ExpiresAt, sub.EndsAt)
		}
		if sub.TierID == o.Tier.ID {
			if sub.EndsAt == 0 {
				return o, apperror.Wrap(ErrSubscription, "subscription_no_expiration", "This subscription does not expire", nil)
			}
			o.Operation = "renew"
			o.StartsAt = sub.EndsAt
		} else {
			o.Operation = "change"
			if err := o.offset(ctx, tx, sub); err != nil {
				return o, err
			}
		}
	}
	if o.Monthly {
		var renewal *ent.BillingSubscription
		if o.Operation == "renew" {
			renewal = sub
		}
		period, err := monthlyPeriod(ctx, tx, account, o.StartsAt, renewal)
		if err != nil {
			return o, err
		}
		o.EndsAt = period.end
	} else if o.Duration > 0 {
		o.EndsAt = o.StartsAt + o.Duration.Milliseconds()
	}
	return o, nil
}

// Carry each original payment through subsequent switches. Prorating cumulative
// sums assigns sub-unit rounding to the final source without losing value.
func (o *Order) offset(ctx context.Context, tx *ent.Tx, sub *ent.BillingSubscription) error {
	if sub.EndsAt == 0 {
		return nil
	}
	rows, err := tx.BillingOrder.Query().Where(bo.SubscriptionIDEQ(sub.ID), bo.StateEQ(payment.Succeeded), bo.KindEQ("subscription")).Order(ent.Asc(bo.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	due, err := ParseAmount(o.Price)
	if err != nil {
		return err
	}
	credit, refund := new(big.Int), new(big.Int)
	for _, row := range rows {
		old, err := readOrder(row)
		if err != nil {
			return err
		}
		if old.EndsAt <= o.CreatedAt || old.EndsAt <= old.StartsAt {
			continue
		}
		left := big.NewInt(old.EndsAt - max(old.StartsAt, o.CreatedAt))
		full := big.NewInt(old.EndsAt - old.StartsAt)
		// Keep ordinary checkout amounts in cents and preserve any finer
		// precision explicitly used by the original funding sources.
		digits := 2
		for _, src := range old.Funds {
			_, fraction, _ := strings.Cut(src.Amount, ".")
			digits = max(digits, len(fraction))
		}
		unit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(amountPrecision-digits)), nil)
		divisor := new(big.Int).Mul(full, unit)
		half := new(big.Int).Rsh(divisor, 1)
		total, allocated := new(big.Int), new(big.Int)
		for _, src := range old.Funds {
			amount, err := parseAmount(src.Amount)
			if err != nil {
				return err
			}
			total.Add(total, amount)
			value := new(big.Int).Mul(total, left)
			value.Add(value, half).Quo(value, divisor).Mul(value, unit)
			remaining := new(big.Int).Sub(value, allocated)
			allocated.Set(value)
			if remaining.Sign() <= 0 {
				continue
			}
			applied := new(big.Int).Set(remaining)
			if due.Cmp(applied) < 0 {
				applied.Set(due)
			}
			if applied.Sign() > 0 {
				o.Funds = append(o.Funds, Allocation{PaymentID: src.PaymentID, Amount: FormatAmount(applied)})
				credit.Add(credit, applied)
				due.Sub(due, applied)
			}
			remaining.Sub(remaining, applied)
			if remaining.Sign() > 0 {
				o.Refunds = append(o.Refunds, Allocation{PaymentID: src.PaymentID, Amount: FormatAmount(remaining), State: payment.Pending})
				refund.Add(refund, remaining)
			}
		}
	}
	o.Credit = FormatAmount(credit)
	o.Due = FormatAmount(due)
	o.Refund = FormatAmount(refund)
	return nil
}

func quoteTime(token string, now int64) (int64, error) {
	prefix, _, ok := strings.Cut(token, ".")
	at, err := strconv.ParseInt(prefix, 10, 64)
	if !ok || err != nil || at > now || at <= now-15*time.Minute.Milliseconds() {
		return 0, ErrQuote
	}
	return at, nil
}
