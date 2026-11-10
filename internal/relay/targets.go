package relay

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/db"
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
	channels := map[string]Channel{}
	for offset := range model.Candidates {
		index := (model.Active + offset) % len(model.Candidates)
		candidate := model.Candidates[index]
		var keys []string
		if candidate.ChannelID != "" {
			channel, ok := channels[candidate.ChannelID]
			if !ok {
				var err error
				channel, err = channelConfig(ctx, s.DB, candidate.ChannelID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				channels[candidate.ChannelID] = channel
			}
			if channel.Enabled {
				keys = enabledKeys(channel, candidate.KeyID)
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

const selectTargetSQL = `UPDATE managed_models
SET active=?,config=json_set(config,'$.active_key_id',?),revision=revision+1
WHERE id=? AND revision=?`

func (s *Service) SwitchTarget(ctx context.Context, actor audit.Actor, id string, index int, keyID string, revision int64) (Model, error) {
	var value Model
	err := s.DB.Atomic(ctx, []db.Module{db.Accounts, db.Audit}, func(tx *sql.Tx) error {
		var err error
		value, err = scanModel(tx.QueryRowContext(ctx, "SELECT "+modelFields+" FROM managed_models WHERE id=?", id))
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
		channel, err := channelConfig(ctx, tx, candidate.ChannelID)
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
		if _, err := tx.ExecContext(ctx, selectTargetSQL, index, keyID, id, revision); err != nil {
			return err
		}
		value.Active, value.ActiveKeyID = index, keyID
		value.Revision++
		return audit.Record(ctx, tx, actor, "model.upstream.switch", id, before, map[string]any{"candidate": index, "key_id": keyID}, nil)
	})
	return value, err
}
