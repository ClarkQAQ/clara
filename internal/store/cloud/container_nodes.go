package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"

	ent "clara/ent/cloud"
	"clara/internal/selected/containers/cloud/spec"
)

type legacyPlacement struct {
	PoolIDs    []string `json:"poolIds"`
	PoolChange string   `json:"poolChange"`
}

func (old legacyPlacement) resolve(p *spec.Policy, members map[string][]string, pinned string) {
	p.NodeChange = old.PoolChange
	if pinned != "" {
		p.NodeID = pinned
		p.AutoMigrate = false
	}
	if p.NodeID != "" || len(p.NodeIDs) > 0 {
		return
	}
	seen := map[string]bool{}
	for _, group := range old.PoolIDs {
		for _, id := range members[group] {
			if !seen[id] {
				p.NodeIDs = append(p.NodeIDs, id)
				seen[id] = true
			}
		}
	}
}

// Expand the old memberships once, in priority order. Never assign an empty
// selection to a different host. The scheduler can keep it queued until edited.
func migrateContainerNodes(ctx context.Context, tx *ent.Tx) error {
	row, err := tx.ContainerState.Get(ctx, 1)
	if err != nil || !bytes.Contains(row.Data, []byte(`"pools"`)) {
		return err
	}
	var old struct {
		Pools      json.RawMessage
		Nodes      map[string]legacyPlacement
		Containers map[string]struct{ Policy, Applied legacyPlacement }
	}
	if err := json.Unmarshal(row.Data, &old); err != nil || old.Pools == nil {
		return err
	}
	members := map[string][]string{}
	for _, id := range slices.Sorted(maps.Keys(old.Nodes)) {
		for _, group := range old.Nodes[id].PoolIDs {
			members[group] = append(members[group], id)
		}
	}
	st := spec.NewState()
	if err := json.Unmarshal(row.Data, &st); err != nil {
		return err
	}
	for id, c := range st.Containers {
		pin := ""
		if c.Source == "manual" {
			pin = c.NodeID
		}
		old.Containers[id].Policy.resolve(&c.Policy, members, pin)
		old.Containers[id].Applied.resolve(&c.Applied, members, pin)
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := tx.ContainerState.UpdateOneID(1).SetData(data).AddRevision(1).Exec(ctx); err != nil {
		return err
	}
	catalog, err := tx.BillingCatalog.Get(ctx, 1)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(catalog.Settings, &settings); err != nil {
		return err
	}
	var tiers []map[string]json.RawMessage
	if settings["tiers"] == nil {
		return nil
	}
	if err := json.Unmarshal(settings["tiers"], &tiers); err != nil {
		return err
	}
	changed := false
	for _, tier := range tiers {
		raw := tier["containers"]
		if raw == nil {
			continue
		}
		var prev struct {
			spec.Policy
			legacyPlacement
		}
		if err := json.Unmarshal(raw, &prev); err != nil {
			return err
		}
		if prev.PoolIDs == nil && prev.PoolChange == "" {
			continue
		}
		prev.resolve(&prev.Policy, members, "")
		tier["containers"], err = json.Marshal(prev.Policy)
		if err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	settings["tiers"], err = json.Marshal(tiers)
	if err != nil {
		return err
	}
	data, err = json.Marshal(settings)
	if err != nil {
		return err
	}
	// Placement does not change purchased resources or invalidate quotes.
	return tx.BillingCatalog.UpdateOneID(1).SetSettings(data).Exec(ctx)
}
