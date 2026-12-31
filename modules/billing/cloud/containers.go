package billing

import (
	"context"
	"slices"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/internal/selected/containers/cloud/control/ledger"
	"clara/internal/selected/containers/cloud/spec"
)

var ErrCapacity = apperror.Wrap(ErrSubscription, "container_capacity_insufficient", "Insufficient container capacity", nil)

func admission(state *spec.State, account, operation string, p spec.Policy, now int64) ([]spec.Hold, error) {
	if p.Count == 0 || p.Admission != "strict" || operation != "open" && operation != "change" {
		return nil, nil
	}
	holds, err := ledger.Plan(state, account, p, now)
	if err != nil {
		return nil, ErrCapacity
	}
	return holds, nil
}

func (s Service) reserveContainers(ctx context.Context, tx *ent.Tx, o *Order, at int64) error {
	if o.Tier.Containers.Admission != "strict" || o.Operation == "renew" {
		return nil
	}
	return ledger.Edit(ctx, s.DB, tx, func(state *spec.State) error {
		holds, err := admission(state, o.AccountID, o.Operation, o.Tier.Containers, at)
		if err == nil && len(holds) > 0 {
			state.Holds[o.Number] = holds
		}
		return err
	})
}

func (s Service) releaseContainers(ctx context.Context, tx *ent.Tx, o *Order) error {
	if o.Tier.Containers.Admission != "strict" || o.Operation == "renew" {
		return nil
	}
	return ledger.Edit(ctx, s.DB, tx, func(state *spec.State) error {
		delete(state.Holds, o.Number)
		return nil
	})
}

// Queue and strict orders use the current placement policy. Never grant the
// subscription before a paid order has passed the final capacity check.
func (s Service) acceptOrder(ctx context.Context, tx *ent.Tx, owner *ent.Account, settings Settings, o *Order, at int64) (int64, error) {
	if o.Tier.ID == "" {
		return s.fulfill(ctx, tx, owner, settings, o, at)
	}
	var subID int64
	err := ledger.Edit(ctx, s.DB, tx, func(state *spec.State) error {
		delete(state.Holds, o.Number)
		tier, _ := settings.tier(o.Tier.ID)
		holds, err := admission(state, owner.ID, o.Operation, tier.Containers, at)
		if err != nil {
			return err
		}
		subID, err = s.fulfill(ctx, tx, owner, settings, o, at)
		if err != nil {
			return err
		}
		o.Tier.Containers = tier.Containers
		ledger.Sync(state, ledger.Grant{AccountID: owner.ID, TierID: tier.ID, SubscriptionID: subID, ValidUntil: o.EndsAt, Policy: tier.Containers}, at, holds)
		ledger.Schedule(state, at)
		return nil
	})
	return subID, err
}

func (s Service) updateContainers(ctx context.Context, tx *ent.Tx, settings Settings, owner, operation string, at int64) error {
	if operation == "" {
		return nil
	}
	sub, err := latestSubscription(ctx, tx, owner)
	if err != nil {
		return err
	}
	g := ledger.Grant{AccountID: owner}
	if isSubscriptionActive(sub, at) {
		g.SubscriptionID, g.ValidUntil = sub.ID, sub.EndsAt
	} else {
		sub = nil
	}
	if tier, ok := settings.effectiveTier(sub); ok {
		g.TierID, g.Policy = tier.ID, tier.Containers
	}
	return ledger.Edit(ctx, s.DB, tx, func(state *spec.State) error {
		holds, err := admission(state, owner, operation, g.Policy, at)
		if err != nil {
			return err
		}
		ledger.Sync(state, g, at, holds)
		ledger.Schedule(state, at)
		return nil
	})
}

func (s Settings) UsesContainerNode(id string) bool {
	return slices.ContainsFunc(s.Tiers, func(t Tier) bool { return slices.Contains(t.Containers.NodeIDs, id) })
}

func (s Settings) UsesContainerImage(id string) bool {
	return slices.ContainsFunc(s.Tiers, func(t Tier) bool { return t.Containers.ImageID == id })
}

func (s Service) ValidateContainerTargets(ctx context.Context, tx *ent.Tx, settings Settings, lock bool) error {
	if !slices.ContainsFunc(settings.Tiers, func(t Tier) bool { return t.Containers.Count > 0 }) {
		return nil
	}
	st, err := ledger.SnapshotInTx(ctx, s.DB, tx, lock)
	if err != nil {
		return err
	}
	for _, tier := range settings.Tiers {
		p := tier.Containers
		// An upgraded tier with no eligible nodes remains readable until an administrator edits it.
		if p.Count > 0 && len(p.NodeIDs) == 0 {
			return apperror.Wrap(ErrInvalid, "container_invalid_target", "Select at least one container node", nil)
		}
		if p.ImageID != "" && st.Images[p.ImageID] == nil {
			return apperror.Wrap(ErrInvalid, "container_invalid_policy", "The selected container image does not exist", nil)
		}
		for _, id := range p.NodeIDs {
			if st.Nodes[id] == nil {
				return apperror.Wrap(ErrInvalid, "container_invalid_target", "A selected container node does not exist", nil)
			}
		}
	}
	return nil
}
