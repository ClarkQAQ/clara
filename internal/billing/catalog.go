package billing

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

	"clara/internal/audit"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/billingcatalog"
	"clara/internal/db/ent/billingsubscription"
	"clara/internal/db/ent/predicate"
	"entgo.io/ent/dialect"
)

const catalogID int64 = 1

func defaultCatalog() Settings {
	return Settings{Base: Rights{PersonalAgent: true, StorageBytes: 256 << 20}}
}

func ensureCatalog(ctx context.Context, tx *ent.Tx) error {
	raw, err := json.Marshal(defaultCatalog())
	if err != nil {
		return err
	}
	return tx.BillingCatalog.Create().SetID(catalogID).SetSettings(raw).
		OnConflictColumns(billingcatalog.FieldID).Ignore().Exec(ctx)
}

func loadCatalog(ctx context.Context, tx *ent.Tx) (Settings, error) {
	return readCatalog(ctx, tx.Client(), false)
}

func readCatalog(ctx context.Context, client *ent.Client, lock bool) (Settings, error) {
	q := client.BillingCatalog.Query().Where(billingcatalog.IDEQ(catalogID))
	if lock {
		q.ForUpdate()
	}
	row, err := q.Only(ctx)
	if ent.IsNotFound(err) {
		return Settings{Base: Rights{PersonalAgent: true, StorageBytes: -1}}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	value, err := DecodeSettings(row.Settings)
	value.Revision = row.Revision
	return value, err
}

func (s Service) CatalogInTx(ctx context.Context, tx *ent.Tx, lock bool) (Settings, error) {
	settings, err := readCatalog(ctx, tx.Client(), lock && s.DB.Dialect() == dialect.Postgres)
	if settings.Base.StorageBytes < 0 {
		settings = defaultCatalog()
	}
	return settings, err
}

func (s Service) accountSettings(ctx context.Context, tx *ent.Tx) (Settings, error) {
	return s.CatalogInTx(ctx, tx, true)
}

func (s Service) Catalog(ctx context.Context) (Settings, error) {
	value, err := readCatalog(ctx, s.DB.Client, false)
	if value.Base.StorageBytes < 0 {
		value = defaultCatalog()
	}
	return value, err
}

func (s Service) SaveCatalog(ctx context.Context, actor audit.Actor, revision int64, input Settings) (Settings, error) {
	var result Settings
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := ensureCatalog(ctx, tx); err != nil {
			return err
		}
		before, err := s.accountSettings(ctx, tx)
		if err != nil {
			return err
		}
		if revision != before.Revision {
			return ErrCatalogChanged
		}
		result, err = s.RestoreCatalog(ctx, tx, before, input)
		if err != nil || result.Revision == revision {
			return err
		}
		return audit.Record(ctx, tx, actor, "billing.catalog.update", "billing_catalog", before, result, nil)
	})
	return result, err
}

func (s Service) RestoreCatalog(ctx context.Context, tx *ent.Tx, before, input Settings) (Settings, error) {
	next := input.Clone()
	next.Revision = before.Revision
	if err := next.Normalize(); err != nil {
		return Settings{}, err
	}
	if _, err := next.ValidateToolChannels(ctx, tx, nil); err != nil {
		return Settings{}, err
	}
	if reflect.DeepEqual(before, next) {
		return next, nil
	}
	next.Revision++
	raw, err := json.Marshal(next)
	if err != nil {
		return Settings{}, err
	}
	if err := tx.BillingCatalog.Create().SetID(catalogID).SetRevision(next.Revision).SetSettings(raw).
		OnConflictColumns(billingcatalog.FieldID).UpdateNewValues().Exec(ctx); err != nil {
		return Settings{}, err
	}
	if err := ApplySettings(ctx, s.DB, tx, before, next, time.UnixMilli(s.timeNow())); err != nil {
		return Settings{}, err
	}
	return next, nil
}

func (s Settings) TierRights(tier Tier) Rights {
	rights := tier.Rights
	if rights.Search.Inherit {
		rights.Search = s.Base.Search
	}
	if rights.Speech.Inherit {
		rights.Speech = s.Base.Speech
	}
	if rights.Document.Inherit {
		rights.Document = s.Base.Document
	}
	if rights.ASR == nil || rights.ASR.Inherit {
		rights.ASR = s.Base.ASR
	}
	if tier.InheritStorage {
		rights.StorageBytes = s.Base.StorageBytes
	}
	return rights
}

func (s Settings) rights(sub *ent.BillingSubscription) Rights {
	if sub != nil {
		if tier, ok := s.tier(sub.TierID); ok {
			return s.TierRights(tier)
		}
	}
	return s.Base
}

func ResolveRights(ctx context.Context, client *ent.Client, accountID string, at int64) (Rights, error) {
	settings, err := readCatalog(ctx, client, false)
	if err != nil || len(settings.Tiers) == 0 {
		return settings.Base, err
	}
	sub, err := client.BillingSubscription.Query().Where(billingsubscription.AccountIDEQ(accountID), subscriptionActiveAt(at)).
		Order(ent.Desc(billingsubscription.FieldID)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return Rights{}, err
	}
	return settings.rights(sub), nil
}

// PersonalAgentAccounts filters before applying scheduler batch limits.
func PersonalAgentAccounts(ctx context.Context, client *ent.Client, at int64) (predicate.Account, error) {
	settings, err := readCatalog(ctx, client, false)
	if err != nil {
		return nil, err
	}
	var differing []string
	for _, tier := range settings.Tiers {
		if tier.Rights.PersonalAgent != settings.Base.PersonalAgent {
			differing = append(differing, tier.ID)
		}
	}
	filter := account.HasBillingSubscriptionsWith(subscriptionActiveAt(at), billingsubscription.TierIDIn(differing...))
	if settings.Base.PersonalAgent {
		return account.Not(filter), nil
	}
	return filter, nil
}
