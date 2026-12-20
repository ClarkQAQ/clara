package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"

	"clara/internal/billing"
)

type backupToolRight struct {
	billing.ToolRight
	Inherit bool `json:"inherit"`
}

type backupRights struct {
	billing.Rights
	Search           backupToolRight  `json:"search"`
	Speech           backupToolRight  `json:"speech"`
	Document         backupToolRight  `json:"document"`
	ASR              *backupToolRight `json:"asr"`
	AdditionalModels []string         `json:"model_ids"`
}

func (r backupToolRight) resolve(base backupToolRight) billing.ToolRight {
	if r.Inherit {
		return base.ToolRight
	}
	return r.ToolRight
}

// Version 1 backups could include inherited rights, additional models and
// a signup grant. Only explicit model access and fallback tiers carry over.
func decodeBackupCatalog(dec *jsontext.Decoder, result *billing.Settings) error {
	type Settings billing.Settings
	var source struct {
		Settings
		Base       backupRights `json:"base"`
		SignupTier string       `json:"default_tier_id"`
		Tiers      []struct {
			billing.Tier
			Rights         backupRights `json:"rights"`
			InheritStorage bool         `json:"inherit_storage"`
		} `json:"tiers"`
	}
	if err := json.UnmarshalDecode(dec, &source); err != nil {
		return err
	}
	*result = billing.Settings(source.Settings)
	for _, raw := range source.Tiers {
		tier, rights := raw.Tier, raw.Rights
		tier.Rights = rights.Rights
		if raw.InheritStorage {
			tier.Rights.StorageBytes = source.Base.StorageBytes
		}
		tier.Rights.Search = rights.Search.resolve(source.Base.Search)
		tier.Rights.Speech = rights.Speech.resolve(source.Base.Speech)
		tier.Rights.Document = rights.Document.resolve(source.Base.Document)
		asr := rights.ASR
		if asr == nil || asr.Inherit {
			asr = source.Base.ASR
		}
		if asr != nil {
			tier.Rights.ASR = new(asr.ToolRight)
		}
		result.Tiers = append(result.Tiers, tier)
	}
	return nil
}
