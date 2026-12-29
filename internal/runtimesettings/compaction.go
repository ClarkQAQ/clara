package runtimesettings

import (
	"cmp"
	"encoding/json"

	"clara/pkg/core/prompt"
)

// A value type keeps snapshots immutable while preserving explicit zeroes in JSON.
type tokenLimit struct {
	value int64
	set   bool
}

func tokens(count int64) tokenLimit { return tokenLimit{value: count, set: true} }

func (l tokenLimit) IsZero() bool { return !l.set }

func (l tokenLimit) MarshalJSON() ([]byte, error) { return json.Marshal(l.value) }

func (l *tokenLimit) UnmarshalJSON(data []byte) error {
	var count int64
	if err := json.Unmarshal(data, &count); err != nil {
		return err
	}
	if count < 0 {
		return ErrInvalid
	}
	*l = tokens(count)
	return nil
}

func (l Limits) Compaction(model ModelLimits) prompt.CompactionPolicy {
	defaults := prompt.DefaultCompactionPolicy()
	return prompt.CompactionPolicy{
		ReserveTokens:    cmp.Or(model.ReserveTokens, l.ReserveTokens, tokens(defaults.ReserveTokens)).value,
		BackgroundTokens: cmp.Or(model.BackgroundTokens, l.BackgroundTokens, tokens(defaults.BackgroundTokens)).value,
		KeepRecentTokens: cmp.Or(model.KeepRecentTokens, l.KeepRecentTokens, tokens(defaults.KeepRecentTokens)).value,
	}
}

func (l Limits) ModelDefaults() ModelLimits {
	return ModelLimits{
		ReserveTokens:    l.ReserveTokens,
		BackgroundTokens: l.BackgroundTokens,
		KeepRecentTokens: l.KeepRecentTokens,
	}.Effective()
}
