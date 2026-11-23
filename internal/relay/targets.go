package relay

import (
	"context"
	"encoding/json"
	"slices"

	"clara-cloud/ent"
	"clara-cloud/ent/managedmodel"
	"clara-cloud/internal/audit"
)

type routeTarget struct {
	Candidate
	index int
}

func enabledKeys(channel Channel, selected string) []string {
	if len(channel.Keys) == 0 && selected == "" {
		return []string{""}
	}
	var ids []string
	for _, key := range channel.Keys {
		if key.Enabled && (selected == "" || key.ID == selected) {
			ids = append(ids, key.ID)
		}
	}
	return ids
}

func (s *Service) targets(ctx context.Context, model Model) ([]routeTarget, error) {
	var ordered []routeTarget
	first := -1
	channels := map[string]*channelSnapshot{}
	for offset := range model.Candidates {
		index := (model.Active + offset) % len(model.Candidates)
		candidate := model.Candidates[index]
		var keys []string
		if id := candidate.ChannelID; id != "" {
			channel, ok := channels[id]
			if !ok {
				var err error
				channel, err = s.cachedChannel(ctx, id)
				if err != nil && !ent.IsNotFound(err) {
					return nil, err
				}
				channels[id] = channel
			}
			if channel != nil && channel.config.Enabled {
				keys = enabledKeys(channel.config, candidate.KeyID)
			}
		}
		if len(keys) == 0 {
			keys = []string{candidate.KeyID}
		}
		for _, keyID := range keys {
			if index == model.Active && keyID == model.ActiveKeyID {
				first = len(ordered)
			}
			target := routeTarget{Candidate: candidate, index: index}
			target.KeyID = keyID
			ordered = append(ordered, target)
		}
		if !model.Automatic {
			break
		}
	}
	if first > 0 {
		ordered = append(slices.Clone(ordered[first:]), ordered[:first]...)
	}
	seen := map[Candidate]bool{}
	return slices.DeleteFunc(ordered, func(target routeTarget) bool {
		if seen[target.Candidate] {
			return true
		}
		seen[target.Candidate] = true
		return false
	}), nil
}

func updateTarget(ctx context.Context, tx *ent.Tx, row *ent.ManagedModel, index int, keyID string) error {
	var config map[string]json.RawMessage
	if err := json.Unmarshal([]byte(row.Config), &config); err != nil {
		return err
	}
	if config == nil {
		config = make(map[string]json.RawMessage)
	}
	config["active_index"], _ = json.Marshal(index)
	config["active_key_id"], _ = json.Marshal(keyID)
	raw, err := json.Marshal(config)
	if err != nil {
		return err
	}
	return tx.ManagedModel.UpdateOneID(row.ID).SetActive(index != 0).SetConfig(string(raw)).AddRevision(1).Exec(ctx)
}

func (s *Service) advanceTarget(ctx context.Context, id string, index int, keyID string, revision int64) (bool, error) {
	var changed routingChange
	err := s.writeRouting(ctx, &changed, func(tx *ent.Tx) error {
		row, err := tx.ManagedModel.Query().Where(managedmodel.IDEQ(id), managedmodel.RevisionEQ(revision)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := updateTarget(ctx, tx, row, index, keyID); err != nil {
			return err
		}
		changed.model = id
		return nil
	})
	return changed.model != "", err
}

func (s *Service) SwitchTarget(ctx context.Context, actor audit.Actor, id string, index int, keyID string, revision int64) (Model, error) {
	var value Model
	var changed routingChange
	err := s.writeRouting(ctx, &changed, func(tx *ent.Tx) error {
		row, err := tx.ManagedModel.Get(ctx, id)
		if err != nil {
			return err
		}
		value, err = decodeModel(row)
		if err != nil {
			return err
		}
		if value.Revision != revision {
			return ErrRevision
		}
		if index < 0 || index >= len(value.Candidates) {
			return ErrRoute
		}
		candidate := value.Candidates[index]
		channel, err := channelConfig(ctx, tx.Client(), candidate.ChannelID)
		if err != nil {
			return err
		}
		keys := enabledKeys(channel, candidate.KeyID)
		if !channel.Enabled || len(keys) == 0 {
			return ErrUpstreamUnavailable
		}
		if keyID == "" {
			keyID = keys[0]
		}
		if !slices.Contains(keys, keyID) {
			return ErrUpstreamUnavailable
		}
		if value.Active == index && value.ActiveKeyID == keyID {
			return nil
		}
		before := map[string]any{"candidate": value.Active, "key_id": value.ActiveKeyID}
		if err := updateTarget(ctx, tx, row, index, keyID); err != nil {
			return err
		}
		value.Active, value.ActiveKeyID = index, keyID
		value.Revision++
		changed.model = id
		return audit.Record(ctx, tx, actor, "model.upstream.switch", id, before, map[string]any{"candidate": index, "key_id": keyID}, nil)
	})
	return value, err
}
