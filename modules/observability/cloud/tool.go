package requestlog

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"time"

	"clara/internal/apperror"
	"clara/internal/selected/billing/cloud"
)

// ToolCharge pins the channel, unit price and funding source for one operation.
type ToolCharge struct {
	store    Store
	wallet   *billing.Service
	id       int64
	started  time.Time
	upstream Upstream
	alias    string
	kind     string
	unit     string
	price    *big.Int
	per      int64
}

func (s Store) StartTool(ctx context.Context, wallet billing.Service, account, kind, channelID, channelName, provider, price string, revision int64) (*ToolCharge, error) {
	return s.StartNamedTool(ctx, wallet, account, kind, channelID, channelName, provider, price, revision, "")
}

func (s Store) StartNamedTool(ctx context.Context, wallet billing.Service, account, kind, channelID, channelName, provider, price string, revision int64, alias string) (*ToolCharge, error) {
	unit, per := billing.ToolUnit(kind)
	if price == "" {
		price = "0"
	}
	if per == 0 || !billing.ValidTokenPrice(price) {
		return nil, billing.ErrInvalid
	}
	rate, err := billing.ParseAmount(price)
	if err != nil {
		return nil, err
	}
	charge := &ToolCharge{
		store: s, started: time.Now(), kind: kind, alias: alias, unit: unit, price: rate, per: per,
		upstream: Upstream{Channel: channelID, ChannelName: channelName, Protocol: provider},
	}
	if rate.Sign() > 0 {
		charge.wallet = &wallet
	}
	snapshot, err := json.Marshal(map[string]any{"price": price, "currency": wallet.Currency, "per": per, "unit": unit})
	if err != nil {
		return nil, err
	}
	entry := Entry{
		Account: account, Kind: kind, Alias: alias, Protocol: "tool", Started: charge.started.UnixMilli(),
		Upstream: &charge.upstream, Price: snapshot, PriceVersion: revision, BillingCurrency: wallet.Currency,
	}
	if profile, err := s.DB.AccountProfile(ctx, account); err == nil {
		entry.AccountName = profile.Label()
	}
	charge.id, _, err = s.startObserved(ctx, entry, Body{State: StateOmitted}, false, charge.wallet)
	if err != nil {
		// A denied reservation still has a request log.
		if charge.id != 0 {
			if finishErr := charge.Finish(ctx, 0, err); finishErr != nil {
				return nil, errors.Join(err, finishErr)
			}
		}
		return nil, err
	}
	return charge, nil
}

// Finish bills completed units even if a later segment failed. Only errors
// finalizing the request are returned; the caller retains the operation error.
func (c *ToolCharge) Finish(ctx context.Context, quantity int64, callErr error) error {
	if c == nil {
		return nil
	}
	if quantity < 0 {
		quantity = 0
		callErr = billing.ErrInvalid
	}
	state, status := "succeeded", http.StatusOK
	attempt := Attempt{
		Channel: c.upstream.Channel, ChannelName: c.upstream.ChannelName, Protocol: c.upstream.Protocol,
		DurationMs: time.Since(c.started).Milliseconds(),
	}
	if callErr != nil {
		state, status = "failed", 0
		code := "tool_request_failed"
		switch {
		case errors.Is(callErr, billing.ErrInsufficient):
			status = http.StatusPaymentRequired
		case errors.Is(callErr, context.Canceled):
			state, code = "canceled", "canceled"
		case errors.Is(callErr, context.DeadlineExceeded):
			code, status = "timeout", http.StatusGatewayTimeout
		}
		if detail, ok := apperror.Details(callErr); ok {
			code = detail.Reason
			if detail.UpstreamHTTPStatus != 0 {
				status = detail.UpstreamHTTPStatus
			}
		}
		if quantity > 0 {
			state = "interrupted"
		}
		attempt.Errors = []AttemptError{{At: time.Now().UnixMilli(), DurationMs: attempt.DurationMs, Code: code, Status: status}}
	}
	attempt.Status, attempt.Result = status, state
	var amount *string
	if callErr == nil || quantity > 0 {
		// Round once after multiplying, since an hourly price may not divide evenly into seconds.
		total := new(big.Int).Mul(c.price, big.NewInt(quantity))
		total.Add(total, big.NewInt(c.per/2)).Quo(total, big.NewInt(c.per))
		value := billing.FormatAmount(total)
		amount = &value
	}
	usage := &Usage{Unit: c.unit, Quantity: &quantity}
	charge := billing.ChargeUsage{Kind: c.kind, Quantity: quantity, ModelAlias: c.alias}
	finalize := func() error {
		done, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.store.settings.Limits().PersistTimeout)
		defer cancel()
		return c.store.finishPriced(done, c.id, 0, state, status, []Attempt{attempt}, usage, &c.upstream, nil, nil, charge, amount, c.wallet)
	}
	err := finalize()
	if err != nil && c.wallet != nil && !errors.Is(err, billing.ErrCurrency) && !errors.Is(err, billing.ErrInvalid) {
		err = finalize()
	}
	return err
}
