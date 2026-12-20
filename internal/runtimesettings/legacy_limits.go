package runtimesettings

import (
	"context"
	"encoding/json"

	"clara/internal/db/ent"
	"clara/internal/db/ent/toolchannel"
)

// LegacyLimits were once stored on the runtime settings singleton.
type LegacyLimits struct {
	ToolLimits
	ModelLimits
	QuestionCount       int64 `json:"question_count,omitzero"`
	QuestionOptions     int64 `json:"question_options,omitzero"`
	OfficeExpandedBytes int64 `json:"office_expanded_bytes,omitzero"`
}

// Move existing overrides once, without rewriting unrelated model or channel fields.
func migrateLimits(ctx context.Context, tx *ent.Tx, row *ent.RuntimeSetting) error {
	if len(row.LimitOverrides) == 0 {
		return nil
	}
	var old LegacyLimits
	if err := json.Unmarshal(row.LimitOverrides, &old); err != nil {
		return err
	}
	if old == (LegacyLimits{}) {
		return nil
	}
	if old.ToolLimits != (ToolLimits{}) {
		channels, err := tx.ToolChannel.Query().Select(toolchannel.FieldID, toolchannel.FieldConfig, toolchannel.FieldKind).All(ctx)
		if err != nil {
			return err
		}
		for _, ch := range channels {
			limits := old.ToolLimits.ForKind(ch.Kind)
			if limits == (ToolLimits{}) {
				continue
			}
			config, err := withLegacyLimits(ch.Config, limits)
			if err != nil {
				return err
			}
			if config != nil {
				if err := tx.ToolChannel.UpdateOneID(ch.ID).SetConfig(config).AddRevision(1).Exec(ctx); err != nil {
					return err
				}
			}
		}
	}
	if old.ModelLimits != (ModelLimits{}) {
		models, err := tx.ManagedModel.Query().All(ctx)
		if err != nil {
			return err
		}
		for _, model := range models {
			config, err := withLegacyLimits([]byte(model.Config), old.ModelLimits)
			if err != nil {
				return err
			}
			if config != nil {
				if err := tx.ManagedModel.UpdateOneID(model.ID).SetConfig(string(config)).AddRevision(1).Exec(ctx); err != nil {
					return err
				}
			}
		}
	}
	var current Limits
	if err := json.Unmarshal(row.LimitOverrides, &current); err != nil {
		return err
	}
	raw, err := json.Marshal(current)
	if err != nil {
		return err
	}
	row.LimitOverrides = raw
	row.Revision++
	return tx.RuntimeSetting.UpdateOneID(row.ID).SetLimitOverrides(raw).SetRevision(row.Revision).Exec(ctx)
}

func withLegacyLimits(raw []byte, limits any) ([]byte, error) {
	var config map[string]json.RawMessage
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	if config == nil || config["limit_overrides"] != nil {
		return nil, nil
	}
	value, err := json.Marshal(limits)
	if err != nil {
		return nil, err
	}
	config["limit_overrides"] = value
	return json.Marshal(config)
}
