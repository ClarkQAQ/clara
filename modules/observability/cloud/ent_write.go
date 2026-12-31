package requestlog

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/requestbody"
	"clara/ent/cloud/requestchange"
	"clara/ent/cloud/requestlog"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	entsql "entgo.io/ent/dialect/sql"
)

type Store struct {
	DB       *store.Store
	settings *runtimesettings.Store
}

func (s Store) WithSettings(settings *runtimesettings.Store) Store {
	s.settings = settings
	return s
}

func New(database *store.Store) Store {
	return Store{DB: database}
}

func (s Store) write(ctx context.Context, apply func(*ent.Tx, *ent.RequestSetting) error) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.DB.LockRequestSettings(ctx, tx)
		if err != nil {
			return err
		}
		return apply(tx, settings)
	})
}

func (s Store) Start(ctx context.Context, account, alias, protocol string, priceVersion int64, price json.RawMessage) (int64, error) {
	id, _, err := s.StartObserved(ctx, Entry{Account: account, Alias: alias, Protocol: protocol, PriceVersion: priceVersion, Price: price}, Body{}, false)
	return id, err
}

func (s Store) StartObserved(ctx context.Context, entry Entry, input Body, observeBodies bool) (int64, int, error) {
	return s.startObserved(ctx, entry, input, observeBodies, nil)
}

// StartBilled admits the request and records its log in one transaction. An
// admission denial has a log to finish, while a storage error rolls it back.
func (s Store) StartBilled(ctx context.Context, entry Entry, input Body, observeBodies bool, wallet billing.Service) (int64, int, error) {
	return s.startObserved(ctx, entry, input, observeBodies, &wallet)
}

func (s Store) startObserved(ctx context.Context, entry Entry, input Body, observeBodies bool, wallet *billing.Service) (int64, int, error) {
	if entry.Started == 0 {
		entry.Started = time.Now().UnixMilli()
	}
	var id int64
	var bodyLimit int
	var admissionErr error
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		// Match the catalog, request settings, account lock order used during imports.
		var catalog billing.Settings
		if wallet != nil {
			var err error
			catalog, err = wallet.CatalogInTx(ctx, tx, true)
			if err != nil {
				return err
			}
		}
		settings, err := s.DB.LockRequestSettings(ctx, tx)
		if err != nil {
			return err
		}
		create := tx.RequestLog.Create().SetAccountID(entry.Account).SetAccountName(entry.AccountName).
			SetAlias(entry.Alias).SetProtocol(entry.Protocol).SetInboundProtocol(entry.InboundProtocol).
			SetCreatedAt(entry.Started).SetPriceVersion(entry.PriceVersion).SetState("running").
			SetRetryStartedAt(entry.RetryStartedAt).SetPriorFailedMs(entry.PriorFailedMs).
			SetPriceName(entry.PriceName).SetBillingCurrency(entry.BillingCurrency)
		if entry.Kind != "" {
			create.SetKind(entry.Kind)
		}
		if entry.Upstream != nil {
			raw, err := json.Marshal(entry.Upstream)
			if err != nil {
				return err
			}
			create.SetUpstream(raw)
		}
		if len(entry.Price) != 0 {
			create.SetPrice(entry.Price)
		}
		row, err := create.Save(ctx)
		if err != nil {
			return err
		}
		id = row.ID
		if wallet != nil {
			admissionErr = wallet.Reserve(ctx, tx, catalog, entry.Account, id, entry.Started)
			if admissionErr != nil && !errors.Is(admissionErr, billing.ErrInsufficient) && !errors.Is(admissionErr, billing.ErrCurrency) {
				return admissionErr
			}
		}
		var outputState string
		switch {
		case input.State == StateOmitted:
			input = Body{State: StateOmitted}
			outputState = StateOmitted
		case observeBodies && !settings.RecordBodies:
			input.State = StateDisabled
			outputState = StateDisabled
		case observeBodies:
			outputState = StatePending
			bodyLimit = int(settings.BodyLimitBytes)
			if input.State == StateSaved && len(input.Data) > bodyLimit {
				input.State = StateTooLarge
			}
		}
		if outputState != "" {
			if err := saveEntBody(ctx, tx, id, requestbody.DirectionInput, input); err != nil {
				return err
			}
			if err := saveEntBody(ctx, tx, id, requestbody.DirectionOutput, Body{State: outputState}); err != nil {
				return err
			}
		}
		return appendEntChange(ctx, tx, id)
	})
	if err != nil {
		return 0, 0, err
	}
	return id, bodyLimit, admissionErr
}

func saveEntBody(ctx context.Context, tx *ent.Tx, sequence int64, direction requestbody.Direction, body Body) error {
	if body.State != StateSaved {
		body.Data = nil
	}
	create := tx.RequestBody.Create().SetSequence(sequence).SetDirection(direction).
		SetState(body.State).SetFormat(body.Format)
	if body.Data != nil {
		create.SetBody(body.Data)
	}
	return create.OnConflictColumns(requestbody.FieldSequence, requestbody.FieldDirection).
		Update(func(update *ent.RequestBodyUpsert) {
			update.SetState(body.State).SetFormat(body.Format)
			if body.Data == nil {
				update.ClearBody()
			} else {
				update.SetBody(body.Data)
			}
		}).Exec(ctx)
}

func (s Store) Finish(ctx context.Context, id int64, state string, status int, attempts []Attempt, usage *Usage) error {
	return s.FinishObserved(ctx, id, state, status, attempts, usage, nil, nil, nil)
}

func (s Store) FinishObserved(ctx context.Context, id int64, state string, status int, attempts []Attempt, usage *Usage, upstream *Upstream, tps *float64, output *Body) error {
	return s.FinishPriced(ctx, id, 0, state, status, attempts, usage, upstream, tps, output, "", nil, nil)
}

func (s Store) FinishPriced(ctx context.Context, id, finishedAt int64, state string, status int, attempts []Attempt, usage *Usage, upstream *Upstream, tps *float64, output *Body, modelAlias string, amount *string, wallet *billing.Service) error {
	return s.finishPriced(ctx, id, finishedAt, state, status, attempts, usage, upstream, tps, output, billing.ChargeUsage{Kind: "model", ModelAlias: modelAlias}, amount, wallet)
}

func (s Store) finishPriced(ctx context.Context, id, finishedAt int64, state string, status int, attempts []Attempt, usage *Usage, upstream *Upstream, tps *float64, output *Body, chargeUsage billing.ChargeUsage, amount *string, wallet *billing.Service) error {
	if attempts == nil {
		attempts = []Attempt{}
	}
	raw, err := json.Marshal(attempts)
	if err != nil {
		return err
	}
	var usageJSON, upstreamJSON json.RawMessage
	var tokens *int64
	if usage != nil {
		usageJSON, err = json.Marshal(usage)
		if err != nil {
			return err
		}
		tokens = usage.Total
		if tokens != nil && *tokens < 0 {
			tokens = nil
		}
		if tokens == nil && usage.Input != nil && usage.Output != nil {
			input, output := *usage.Input, *usage.Output
			if input >= 0 && output >= 0 && input <= math.MaxInt64-output {
				total := input + output
				tokens = &total
			}
		}
	}
	if upstream != nil {
		upstreamJSON, err = json.Marshal(upstream)
		if err != nil {
			return err
		}
	}
	return s.write(ctx, func(tx *ent.Tx, settings *ent.RequestSetting) error {
		if finishedAt == 0 {
			finishedAt = time.Now().UnixMilli()
		}
		finish := tx.RequestLog.Update().Where(requestlog.IDEQ(id), requestlog.FinishedAtEQ(0)).
			SetState(state).SetStatus(int64(status)).SetFinishedAt(finishedAt).SetAttempts(raw)
		if usageJSON != nil {
			finish.SetUsage(usageJSON)
		} else {
			finish.ClearUsage()
		}
		if upstreamJSON != nil {
			finish.SetUpstream(upstreamJSON)
		} else {
			finish.ClearUpstream()
		}
		if tokens != nil {
			finish.SetTokens(*tokens)
		} else {
			finish.ClearTokens()
		}
		if tps != nil {
			finish.SetTps(*tps)
		} else {
			finish.ClearTps()
		}
		if amount != nil {
			finish.SetAmount(*amount)
		}
		count, err := finish.Save(ctx)
		if err != nil || count == 0 {
			return err
		}
		if wallet != nil {
			if amount == nil || chargeUsage.Kind != "model" && chargeUsage.Quantity == 0 {
				if err := wallet.Release(ctx, tx, id); err != nil {
					return err
				}
			} else {
				charge, err := wallet.SettleUsage(ctx, tx, id, *amount, wallet.Currency, chargeUsage)
				if err != nil {
					return err
				}
				if charge.BalanceAmount != "" {
					if err := tx.RequestLog.UpdateOneID(id).SetBalanceAmount(charge.BalanceAmount).Exec(ctx); err != nil {
						return err
					}
				}
			}
		}
		settings.CompletedCount += int64(count)
		if output != nil {
			if err := saveEntBody(ctx, tx, id, requestbody.DirectionOutput, *output); err != nil {
				return err
			}
		}
		if err := appendEntChange(ctx, tx, id); err != nil {
			return err
		}
		return pruneEnt(ctx, tx, settings)
	})
}

func (s Store) RecordAttempts(ctx context.Context, id int64, attempts []Attempt) error {
	raw, err := json.Marshal(attempts)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx, _ *ent.RequestSetting) error {
		if err := tx.RequestLog.Update().Where(requestlog.IDEQ(id), requestlog.FinishedAtEQ(0)).SetAttempts(raw).Exec(ctx); err != nil {
			return err
		}
		return appendEntChange(ctx, tx, id)
	})
}

func (s Store) Recover(ctx context.Context) error {
	return s.write(ctx, func(tx *ent.Tx, settings *ent.RequestSetting) error {
		if err := (billing.Service{DB: s.DB}).ReleaseAll(ctx, tx); err != nil {
			return err
		}
		count, err := tx.RequestLog.Update().Where(requestlog.FinishedAtEQ(0)).
			SetState("interrupted").SetFinishedAt(time.Now().UnixMilli()).Save(ctx)
		if err != nil {
			return err
		}
		settings.CompletedCount += int64(count)
		if count > 0 {
			if err := tx.RequestBody.Update().Where(requestbody.StateEQ(StatePending)).SetState(StateInterrupted).Exec(ctx); err != nil {
				return err
			}
			if err := appendEntChange(ctx, tx, 0); err != nil {
				return err
			}
		}
		return pruneEnt(ctx, tx, settings)
	})
}

func (s Store) Prune(ctx context.Context, tx *ent.Tx) error {
	settings, err := s.DB.LockRequestSettings(ctx, tx)
	if err != nil {
		return err
	}
	return pruneEnt(ctx, tx, settings)
}

func pruneEnt(ctx context.Context, tx *ent.Tx, settings *ent.RequestSetting) error {
	cutoff := time.Now().UnixMilli() - settings.Days*86400000
	aged, err := tx.RequestLog.Delete().Where(requestlog.FinishedAtGT(0), requestlog.CreatedAtLT(cutoff)).Exec(ctx)
	if err != nil {
		return err
	}
	settings.CompletedCount -= int64(aged)
	var excess int
	for settings.CompletedCount > settings.MaxEntries {
		batch := int(min(1000, settings.CompletedCount-settings.MaxEntries))
		ids, err := tx.RequestLog.Query().Where(requestlog.FinishedAtGT(0)).
			Order(requestlog.ByCreatedAt(), requestlog.ByID()).Limit(batch).IDs(ctx)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			settings.CompletedCount = 0
			break
		}
		deleted, err := tx.RequestLog.Delete().Where(requestlog.IDIn(ids...)).Exec(ctx)
		if err != nil {
			return err
		}
		excess += deleted
		settings.CompletedCount -= int64(deleted)
	}
	if aged+excess > 0 {
		if err := appendEntChange(ctx, tx, 0); err != nil {
			return err
		}
	}
	latest, err := tx.RequestChange.Query().Order(requestchange.ByID(entsql.OrderDesc())).FirstID(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	floor := max(settings.CursorFloor, latest-100000)
	if err := tx.RequestSetting.UpdateOneID(1).SetCursorFloor(floor).
		SetCompletedCount(max(0, settings.CompletedCount)).Exec(ctx); err != nil {
		return err
	}
	_, err = tx.RequestChange.Delete().Where(requestchange.IDLTE(floor)).Exec(ctx)
	return err
}

func (s Store) Clear(ctx context.Context, tx *ent.Tx, from, until int64) (int64, error) {
	settings, err := s.DB.LockRequestSettings(ctx, tx)
	if err != nil {
		return 0, err
	}
	count, err := tx.RequestLog.Delete().Where(requestlog.FinishedAtGT(0), requestlog.CreatedAtGTE(from), requestlog.CreatedAtLT(until)).Exec(ctx)
	if err != nil || count == 0 {
		return int64(count), err
	}
	if err := tx.RequestSetting.UpdateOneID(1).SetCompletedCount(max(0, settings.CompletedCount-int64(count))).Exec(ctx); err != nil {
		return 0, err
	}
	return int64(count), appendEntChange(ctx, tx, 0)
}

func appendEntChange(ctx context.Context, tx *ent.Tx, sequence int64) error {
	return tx.RequestChange.Create().SetRequestSequence(sequence).Exec(ctx)
}
