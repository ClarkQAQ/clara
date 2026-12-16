package billing

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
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

func ensureCatalog(ctx context.Context, tx *ent.Tx) error {
	raw, err := json.Marshal(Settings{})
	if err != nil {
		return err
	}
	return tx.BillingCatalog.Create().SetID(catalogID).SetSettings(raw).
		OnConflictColumns(billingcatalog.FieldID).Ignore().Exec(ctx)
}

func upgradeCatalog(ctx context.Context, tx *ent.Tx) error {
	row, err := tx.BillingCatalog.Get(ctx, catalogID)
	if err != nil {
		return err
	}
	var settings Settings
	if err := json.Unmarshal(row.Settings, &settings); err != nil {
		return err
	}
	if !settings.UpgradeLegacy() {
		return nil
	}
	if err := settings.Normalize(); err != nil {
		return err
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	// Keep the revision used by pending orders. Prices and offers are unchanged.
	return tx.BillingCatalog.UpdateOneID(catalogID).SetSettings(raw).Exec(ctx)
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
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	value, err := DecodeSettings(row.Settings)
	value.Revision = row.Revision
	return value, err
}

func (s Service) CatalogInTx(ctx context.Context, tx *ent.Tx, lock bool) (Settings, error) {
	return readCatalog(ctx, tx.Client(), lock && s.DB.Dialect() == dialect.Postgres)
}

func (s Service) accountSettings(ctx context.Context, tx *ent.Tx) (Settings, error) {
	return s.CatalogInTx(ctx, tx, true)
}

func (s Service) Catalog(ctx context.Context) (Settings, error) {
	return readCatalog(ctx, s.DB.Client, false)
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
	next.PaymentVersion = before.PaymentVersion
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
	// Keep pending quotes valid after display or fallback changes.
	next.PaymentVersion = nil
	if reflect.DeepEqual(before.paymentTerms(), next.paymentTerms()) {
		next.PaymentVersion = new(before.PaymentRevision())
	}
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

func (s Settings) paymentTerms() Settings {
	terms := s.Clone()
	terms.Plans, terms.Revision, terms.PaymentVersion = nil, 0, nil
	terms.DefaultTierID = ""
	for i := range terms.Tiers {
		tier := &terms.Tiers[i]
		tier.PlanID, tier.Name, tier.Label, tier.Description = "", "", "", ""
		tier.Featured, tier.Benefits = false, nil
		for j := range tier.Offers {
			tier.Offers[j].Name = ""
		}
		for j := range tier.Windows {
			tier.Windows[j].Name = ""
		}
		slices.Sort(tier.Rights.ModelIDs)
		slices.SortFunc(tier.Offers, func(a, b Offer) int { return strings.Compare(a.ID, b.ID) })
		slices.SortFunc(tier.Windows, func(a, b QuotaWindow) int { return strings.Compare(a.ID, b.ID) })
	}
	slices.SortFunc(terms.Tiers, func(a, b Tier) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(terms.Topups, func(a, b Topup) int { return strings.Compare(a.ID, b.ID) })
	return terms
}

func (s Settings) effectiveTier(sub *ent.BillingSubscription) (Tier, bool) {
	if sub != nil {
		return s.tier(sub.TierID)
	}
	return s.DefaultTier()
}

func (s Settings) rights(sub *ent.BillingSubscription) Rights {
	if tier, ok := s.effectiveTier(sub); ok {
		return tier.Rights
	}
	return Rights{StorageDisabled: true}
}

// ResolveEffectiveTier prefers an active subscription, including archived plans.
func ResolveEffectiveTier(ctx context.Context, client *ent.Client, accountID string, at int64) (Tier, bool, error) {
	settings, err := readCatalog(ctx, client, false)
	if err != nil || len(settings.Tiers) == 0 {
		return Tier{}, false, err
	}
	sub, err := client.BillingSubscription.Query().Where(billingsubscription.AccountIDEQ(accountID), subscriptionActiveAt(at)).
		Order(ent.Desc(billingsubscription.FieldID)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return Tier{}, false, err
	}
	tier, ok := settings.effectiveTier(sub)
	return tier, ok, nil
}

func ResolveRights(ctx context.Context, client *ent.Client, accountID string, at int64) (Rights, error) {
	tier, ok, err := ResolveEffectiveTier(ctx, client, accountID, at)
	if !ok {
		return Rights{StorageDisabled: true}, err
	}
	return tier.Rights, nil
}

// PersonalAgentAccounts filters before applying scheduler batch limits.
func PersonalAgentAccounts(ctx context.Context, client *ent.Client, at int64) (predicate.Account, error) {
	settings, err := readCatalog(ctx, client, false)
	if err != nil {
		return nil, err
	}
	var enabled []string
	for _, tier := range settings.Tiers {
		if tier.Rights.PersonalAgent {
			enabled = append(enabled, tier.ID)
		}
	}
	filter := account.HasBillingSubscriptionsWith(subscriptionActiveAt(at), billingsubscription.TierIDIn(enabled...))
	if settings.rights(nil).PersonalAgent {
		filter = account.Or(filter, account.Not(account.HasBillingSubscriptionsWith(subscriptionActiveAt(at))))
	}
	return filter, nil
}
