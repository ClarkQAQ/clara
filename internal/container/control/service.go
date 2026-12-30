// Package control provides transactional scheduling and access to Cloud container state.
package control

import (
	"context"
	"slices"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	bo "clara/ent/cloud/billingorder"
	sub "clara/ent/cloud/billingsubscription"
	"clara/internal/billing"
	"clara/internal/billing/payment"
	"clara/internal/container/control/ledger"
	"clara/internal/container/spec"
	store "clara/internal/store/cloud"
)

type Service struct{ db *store.Store }

func New(db *store.Store) *Service { return &Service{db: db} }

func (s *Service) Snapshot(ctx context.Context) (spec.State, error) {
	return ledger.Snapshot(ctx, s.db)
}

func (s *Service) Apply(ctx context.Context, change func(*spec.State) error) error {
	return s.db.Write(ctx, func(tx *ent.Tx) error { return ledger.Edit(ctx, s.db, tx, change) })
}

// ApplyCatalog serializes deletion of a pool or image with tier edits.
// Always take the catalog lock before locking the capacity record.
func (s *Service) ApplyCatalog(ctx context.Context, change func(*spec.State, billing.Settings) error) error {
	return s.db.Write(ctx, func(tx *ent.Tx) error {
		settings, err := (billing.Service{DB: s.db}).CatalogInTx(ctx, tx, true)
		if err != nil {
			return err
		}
		return ledger.Edit(ctx, s.db, tx, func(state *spec.State) error { return change(state, settings) })
	})
}

func Schedule(s *spec.State, now int64) { ledger.Schedule(s, now) }

func Fits(s *spec.State, n *spec.Node, cpus int, memoryMiB, diskMiB int64) bool {
	return ledger.Fits(s, n, cpus, memoryMiB, diskMiB)
}

func Migrate(s *spec.State, c *spec.Container, n *spec.Node) error { return ledger.Migrate(s, c, n) }

func Resize(c *spec.Container, policy spec.Policy) error { return ledger.Resize(c, policy) }

func (s *Service) Reconcile(ctx context.Context) error {
	return s.reconcile(ctx, time.Now().UnixMilli())
}

func (s *Service) reconcile(ctx context.Context, now int64) error {
	return s.db.Write(ctx, func(tx *ent.Tx) error {
		settings, err := (billing.Service{DB: s.db}).CatalogInTx(ctx, tx, true)
		if err != nil {
			return err
		}
		return ledger.Edit(ctx, s.db, tx, func(state *spec.State) error {
			grants, err := effectiveGrants(ctx, tx, state, settings, now)
			if err != nil {
				return err
			}
			ledger.SyncBatch(state, grants, now)
			if err := cleanup(ctx, tx, state, now); err != nil {
				return err
			}
			Schedule(state, now)
			return nil
		})
	})
}

// Each IN query stays below SQLite's host parameter count. All pages are read
// under the same catalog lock as subscription changes.
const pageSize = 256

func effectiveGrants(ctx context.Context, tx *ent.Tx, state *spec.State, settings billing.Settings, now int64) (map[string]ledger.Grant, error) {
	policies := make(map[string]spec.Policy)
	for _, t := range settings.Tiers {
		if t.Containers.Count > 0 {
			policies[t.ID] = t.Containers
		}
	}
	if len(policies) == 0 && len(state.Containers) == 0 {
		return nil, nil
	}
	grants := map[string]ledger.Grant{}
	fallback, _ := settings.DefaultTier()
	if fallback.Containers.Count > 0 {
		cursor := ""
		for {
			ids, err := tx.Account.Query().Where(account.IDGT(cursor)).Order(ent.Asc(account.FieldID)).Limit(pageSize).IDs(ctx)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				grants[id] = ledger.Grant{AccountID: id, TierID: fallback.ID, Policy: fallback.Containers}
			}
			if len(ids) < pageSize {
				break
			}
			cursor = ids[len(ids)-1]
		}
	} else {
		owners := make(map[string]bool)
		var ids []string
		for _, c := range state.Containers {
			if !owners[c.AccountID] {
				ids = append(ids, c.AccountID)
				owners[c.AccountID] = true
			}
		}
		for batch := range slices.Chunk(ids, pageSize) {
			existing, err := tx.Account.Query().Where(account.IDIn(batch...)).IDs(ctx)
			if err != nil {
				return nil, err
			}
			for _, id := range existing {
				grants[id] = ledger.Grant{AccountID: id}
			}
		}
	}
	if len(policies) == 0 {
		return grants, nil
	}
	var cursor int64
	for {
		rows, err := tx.BillingSubscription.Query().Where(sub.IDGT(cursor), sub.IsDefaultEQ(false), sub.StartsAtLTE(now), sub.Or(sub.EndsAtEQ(0), sub.EndsAtGT(now))).
			Order(ent.Asc(sub.FieldID)).Limit(pageSize).Select(sub.FieldID, sub.FieldAccountID, sub.FieldTierID, sub.FieldEndsAt).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			grants[row.AccountID] = ledger.Grant{AccountID: row.AccountID, TierID: row.TierID, SubscriptionID: row.ID, ValidUntil: row.EndsAt, Policy: policies[row.TierID]}
			cursor = row.ID
		}
		if len(rows) < pageSize {
			break
		}
	}
	return grants, nil
}

func cleanup(ctx context.Context, tx *ent.Tx, state *spec.State, now int64) error {
	var candidates []*spec.Container
	var owners []string
	seen := map[string]bool{}
	for _, c := range state.Containers {
		if c.Grant != "retained" || c.RetainUntil > now {
			continue
		}
		if n := state.Nodes[c.NodeID]; n == nil || !n.Online {
			continue
		}
		candidates = append(candidates, c)
		if c.Source == "subscription" && !seen[c.AccountID] {
			seen[c.AccountID] = true
			owners = append(owners, c.AccountID)
		}
	}
	pending := map[string]bool{}
	for batch := range slices.Chunk(owners, pageSize) {
		ids, err := tx.BillingOrder.Query().Where(bo.AccountIDIn(batch...), bo.KindEQ("subscription"), bo.StateIn(payment.Pending, payment.Processing, "scheduled")).Unique(true).Select(bo.FieldAccountID).Strings(ctx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			pending[id] = true
		}
	}
	for _, c := range candidates {
		if c.Source == "subscription" && pending[c.AccountID] {
			continue
		}
		c.Grant = "deleting"
		c.GrantVersion++
		c.Revision++
	}
	return nil
}
