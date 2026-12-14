package billing

import (
	"context"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/toolchannel"
)

var ErrToolChannel = apperror.Wrap(ErrInvalid, "billing_tool_channel_invalid", "Select an existing channel of the correct tool type", nil)

func (s Settings) ToolReferences() (map[string]string, error) {
	refs := make(map[string]string)
	add := func(kind string, r ToolRight, base bool) error {
		if r.Inherit && (base || r.ChannelID != "") {
			return ErrToolChannel
		}
		if r.ChannelID != "" {
			if old, exists := refs[r.ChannelID]; exists && old != kind {
				return ErrToolChannel
			}
			refs[r.ChannelID] = kind
		}
		return nil
	}
	addRights := func(r Rights, base bool) error {
		if err := add("search", r.Search, base); err != nil {
			return err
		}
		if err := add("speech", r.Speech, base); err != nil {
			return err
		}
		if r.ASR != nil {
			if err := add("asr", *r.ASR, base); err != nil {
				return err
			}
		}
		return add("document", r.Document, base)
	}
	if err := addRights(s.Base, true); err != nil {
		return nil, err
	}
	for _, tier := range s.Tiers {
		if err := addRights(tier.Rights, false); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

// pending contains channels that will be created in the same backup transaction.
func (s Settings) ValidateToolChannels(ctx context.Context, tx *ent.Tx, pending map[string]string) (map[string]int64, error) {
	refs, err := s.ToolReferences()
	if err != nil {
		return nil, err
	}
	var ids []string
	for id, kind := range refs {
		if pending[id] != kind {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.ToolChannel.Query().Where(toolchannel.IDIn(ids...)).Select(toolchannel.FieldID, toolchannel.FieldKind, toolchannel.FieldRevision).All(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(ids) {
		return nil, ErrToolChannel
	}
	revisions := make(map[string]int64, len(rows))
	for _, row := range rows {
		if refs[row.ID] != row.Kind {
			return nil, ErrToolChannel
		}
		revisions[row.ID] = row.Revision
	}
	return revisions, nil
}
