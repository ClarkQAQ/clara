package relay

import (
	"context"
	"encoding/json"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/managedmodel"
	"clara/internal/selected/audit/cloud"
)

type routeTarget struct {
	Candidate
	index int
}

func (key Key) available(kind string) bool {
	return key.Enabled && (kind != ChannelKindCodex || key.HasSecret && !key.ReauthRequired)
}

func enabledKeys(channel Channel, selected string) []string {
	if len(channel.Keys) == 0 && selected == "" && channel.Kind != ChannelKindCodex {
		return []string{""}
	}
	var ids []string
	for _, key := range channel.Keys {
		if key.available(channel.Kind) && (selected == "" || key.ID == selected) {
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
		channel, ok := channels[candidate.ChannelID]
		if !ok {
			var err error
			channel, err = s.cachedChannel(ctx, candidate.ChannelID)
			if err != nil && !ent.IsNotFound(err) {
				return nil, err
			}
			channels[candidate.ChannelID] = channel
		}
		var keys []string
		if channel != nil && channel.config.Enabled {
			keys = enabledKeys(channel.config, candidate.KeyID)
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

func (s *Service) advanceTarget(ctx context.Context, id string, next routeTarget, revision int64) (bool, error) {
	var changed routingChange
	err := s.writeRouting(ctx, &changed, func(tx *ent.Tx) error {
		row, err := tx.ManagedModel.Query().Where(managedmodel.IDEQ(id), managedmodel.RevisionEQ(revision)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		// An all-keys candidate can lose a key without changing the model revision.
		if next.KeyID != "" {
			channel, err := s.cachedChannelLocked(ctx, tx.Client(), next.ChannelID)
			if err != nil {
				return err
			}
			if !hasKey(channel.config.Keys, next.KeyID) {
				return nil
			}
		}
		if err := updateTarget(ctx, tx, row, next.index, next.KeyID); err != nil {
			return err
		}
		changed.models = []string{id}
		return nil
	})
	return len(changed.models) > 0, err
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
		changed.models = []string{id}
		return audit.Record(ctx, tx, actor, "model.upstream.switch", id, before, map[string]any{"candidate": index, "key_id": keyID}, nil)
	})
	return value, err
}
