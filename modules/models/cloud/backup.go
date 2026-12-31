package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/managedmodel"
	"clara/ent/cloud/modelchannel"
	"clara/internal/apperror"
	"clara/internal/selected/settings/cloud"
)

type BackupChannel struct {
	Limits         runtimesettings.ChannelLimits `json:"limit_overrides,omitzero"`
	ID             string                        `json:"id"`
	Kind           string                        `json:"kind,omitempty"`
	Name           string                        `json:"name"`
	Endpoint       string                        `json:"endpoint"`
	Protocols      []string                      `json:"protocols"`
	Models         []string                      `json:"models"`
	ModelProtocols map[string]string             `json:"model_protocols,omitempty"`
	Enabled        bool                          `json:"enabled"`
	Keys           []BackupKey                   `json:"keys,omitempty"`
	Headers        []BackupHeader                `json:"headers,omitempty"`
	Parameters     json.RawMessage               `json:"parameters,omitempty"`
}

type BackupKey struct {
	ID      string              `json:"id"`
	Name    string              `json:"name"`
	Enabled bool                `json:"enabled"`
	Secret  string              `json:"secret,omitempty"`
	Codex   *CodexAuthorization `json:"codex,omitempty"`
}

type BackupHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type BackupModel struct {
	Limits            runtimesettings.ModelLimits `json:"limit_overrides,omitzero"`
	ID                string                      `json:"id"`
	DisplayName       string                      `json:"display_name,omitempty"`
	AllRequestsPrompt string                      `json:"all_requests_prompt,omitempty"`
	AgentPrompt       string                      `json:"agent_prompt,omitempty"`
	APIEnabled        bool                        `json:"api_enabled"`
	InternalEnabled   bool                        `json:"internal_enabled"`
	SubscriptionOnly  bool                        `json:"subscription_only,omitempty"`
	ContextWindow     int64                       `json:"context_window"`
	MaxOutputTokens   int64                       `json:"max_output_tokens"`
	Modalities        []string                    `json:"modalities,omitempty"`
	ReasoningLevels   []BackupReasoningLevel      `json:"reasoning_levels,omitempty"`
	Candidates        []Candidate                 `json:"candidates,omitempty"`
	Automatic         bool                        `json:"automatic"`
	Active            int                         `json:"active"`
	ActiveKeyID       string                      `json:"active_key_id,omitempty"`
	Price             *Price                      `json:"price,omitempty"`
}

type BackupReasoningLevel struct {
	Level       string `json:"level"`
	DisplayName string `json:"display_name,omitempty"`
}

type BackupRoutingIssue struct {
	Section  string
	ID       string
	Reason   string
	Blocking bool
	Params   map[string]string
}

type RoutingBackupPlan struct {
	ChannelCreated int
	ChannelUpdated int
	ChannelSkipped int
	ModelCreated   int
	ModelUpdated   int
	ModelSkipped   int
	Issues         []BackupRoutingIssue
	Fingerprint    string
	channels       []backupChannelWrite
	models         []backupModelWrite
}

type backupChannelWrite struct {
	value   Channel
	secrets credentials
	exists  bool
}

type backupModelWrite struct {
	value  Model
	old    Model
	exists bool
}

const (
	backupChannelsSection = "model_channels"
	backupModelsSection   = "models"
)

func (s *Service) ExportBackupRouting(ctx context.Context, tx *ent.Tx, channels, models bool) ([]BackupChannel, []BackupModel, error) {
	var channelBackups []BackupChannel
	var modelBackups []BackupModel
	configs := make(map[string]Channel)
	if channels || models {
		query := tx.ModelChannel.Query().Order(ent.Asc(modelchannel.FieldID))
		if !channels {
			query.Select(modelchannel.FieldID, modelchannel.FieldConfig)
		}
		rows, err := query.All(ctx)
		if err != nil {
			return nil, nil, err
		}
		if channels {
			channelBackups = make([]BackupChannel, 0, len(rows))
		}
		for _, row := range rows {
			value, err := decodeChannel(row)
			if err != nil {
				return nil, nil, err
			}
			if models {
				configs[row.ID] = value
			}
			if !channels {
				continue
			}
			secrets, err := s.decryptChannelCredentials(row.ID, row.Credentials)
			if err != nil {
				return nil, nil, err
			}
			backup := BackupChannel{
				ID: row.ID, Kind: value.Kind, Name: value.Name, Endpoint: value.Endpoint, Protocols: value.Protocols,
				Limits: value.Limits, Models: value.Models, ModelProtocols: value.ModelProtocols, Enabled: value.Enabled,
			}
			for _, key := range value.Keys {
				entry := BackupKey{ID: key.ID, Name: key.Name, Enabled: key.Enabled, Secret: secrets.Keys[key.ID]}
				if value.Kind == ChannelKindCodex {
					grant := secrets.Codex[key.ID]
					if !grant.valid() {
						return nil, nil, ErrCodexReauthRequired
					}
					entry.Codex = &grant
				}
				backup.Keys = append(backup.Keys, entry)
			}
			for _, header := range value.Headers {
				backup.Headers = append(backup.Headers, BackupHeader{Name: header.Name, Value: secrets.Headers[header.Name]})
			}
			if len(secrets.Parameters) != 0 {
				backup.Parameters, err = json.Marshal(secrets.Parameters)
				if err != nil {
					return nil, nil, err
				}
			}
			channelBackups = append(channelBackups, backup)
		}
	}
	if models {
		values, err := managedModels(ctx, tx.Client())
		if err != nil {
			return nil, nil, err
		}
		modelBackups = make([]BackupModel, 0, len(values))
		for _, value := range values {
			if value.Price != nil {
				value.Price.Currency = ""
			}
			if value.Active >= 0 && value.Active < len(value.Candidates) {
				candidate := value.Candidates[value.Active]
				value.setActiveKey(configs[candidate.ChannelID], candidate)
			}
			backup := BackupModel{
				Limits: value.Limits,
				ID:     value.ID, DisplayName: value.DisplayName, APIEnabled: value.APIEnabled, InternalEnabled: value.InternalEnabled, SubscriptionOnly: value.SubscriptionOnly,
				AllRequestsPrompt: value.AllRequestsPrompt, AgentPrompt: value.AgentPrompt,
				ContextWindow: value.ContextWindow, MaxOutputTokens: value.MaxOutput, Modalities: value.Modalities,
				Candidates: value.Candidates, Automatic: value.Automatic, Active: value.Active, ActiveKeyID: value.ActiveKeyID,
				Price: value.Price,
			}
			for _, level := range value.Levels() {
				backup.ReasoningLevels = append(backup.ReasoningLevels, BackupReasoningLevel(level))
			}
			modelBackups = append(modelBackups, backup)
		}
	}
	return channelBackups, modelBackups, nil
}

func (s *Service) PlanBackupRouting(ctx context.Context, tx *ent.Tx, channels []BackupChannel, models []BackupModel, overwrite bool, sourceCurrency string) (RoutingBackupPlan, error) {
	var plan RoutingBackupPlan
	if len(channels)+len(models) == 0 {
		return plan, nil
	}
	channelRows, err := tx.ModelChannel.Query().Order(ent.Asc(modelchannel.FieldID)).All(ctx)
	if err != nil {
		return plan, err
	}
	modelRows, err := tx.ManagedModel.Query().Order(ent.Asc(managedmodel.FieldID)).All(ctx)
	if err != nil {
		return plan, err
	}

	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	finalChannels := make(map[string]Channel, len(channelRows)+len(channels))
	currentChannels := make(map[string]*ent.ModelChannel, len(channelRows))
	for _, row := range channelRows {
		value, err := decodeChannel(row)
		if err != nil {
			return plan, err
		}
		finalChannels[row.ID] = value
		currentChannels[row.ID] = row
		if err := encoder.Encode(struct {
			Channel     *ent.ModelChannel
			Credentials []byte
		}{row, row.Credentials}); err != nil {
			return plan, err
		}
	}
	currentModels := make(map[string]Model, len(modelRows))
	for _, row := range modelRows {
		value, err := decodeModel(row)
		if err != nil {
			return plan, err
		}
		currentModels[row.ID] = value
		if err := encoder.Encode(row); err != nil {
			return plan, err
		}
	}
	plan.Fingerprint = hex.EncodeToString(hash.Sum(nil))

	changedChannels, err := s.planBackupChannels(&plan, channels, overwrite, currentChannels, finalChannels)
	if err != nil {
		return plan, err
	}
	changedModels := s.planBackupModels(&plan, models, overwrite, sourceCurrency, finalChannels, currentModels)
	for _, row := range modelRows {
		if changedModels[row.ID] {
			continue
		}
		model := currentModels[row.ID]
		for index, target := range model.Candidates {
			before, changed := changedChannels[target.ChannelID]
			if !changed {
				continue
			}
			activeKey := backupManualKey(model, index)
			if !hasKey(before.Keys, activeKey) {
				activeKey = ""
			}
			if reason, params := backupTargetIssue(target, activeKey, finalChannels); reason != "" {
				params["model_id"] = row.ID
				plan.issue(backupChannelsSection, target.ChannelID, "backup_model_channel_in_use", params)
				break
			}
		}
	}
	return plan, nil
}

func (s *Service) planBackupChannels(plan *RoutingBackupPlan, channels []BackupChannel, overwrite bool, current map[string]*ent.ModelChannel, final map[string]Channel) (map[string]Channel, error) {
	seen := make(map[string]bool, len(channels))
	changed := make(map[string]Channel, len(channels))
	for _, backup := range channels {
		if seen[backup.ID] {
			plan.issue(backupChannelsSection, backup.ID, "backup_duplicate_id", nil)
			continue
		}
		seen[backup.ID] = true
		row, exists := current[backup.ID]
		if exists && !overwrite {
			plan.ChannelSkipped++
			continue
		}
		channel, secrets, err := prepareBackupChannel(backup)
		if err != nil {
			plan.domainIssue(backupChannelsSection, backup.ID, err)
			continue
		}
		if secrets.hasValues() && s.key == nil {
			plan.issue(backupChannelsSection, backup.ID, "backup_channel_encryption_unavailable", nil)
			continue
		}
		if exists && equalJSON(final[backup.ID], channel) && (len(row.Credentials) != 0) == secrets.hasValues() {
			stored, err := s.decryptChannelCredentials(backup.ID, row.Credentials)
			if err != nil {
				return nil, err
			}
			if equalJSON(stored, secrets) {
				plan.ChannelSkipped++
				continue
			}
		}
		plan.channels = append(plan.channels, backupChannelWrite{channel, secrets, exists})
		changed[backup.ID] = final[backup.ID]
		final[backup.ID] = channel
		if exists {
			plan.ChannelUpdated++
		} else {
			plan.ChannelCreated++
		}
	}
	return changed, nil
}

func prepareBackupChannel(backup BackupChannel) (Channel, credentials, error) {
	if backup.ID == "" {
		return Channel{}, credentials{}, ErrRoute
	}
	channel := Channel{
		ID: backup.ID, Kind: backup.Kind, Name: backup.Name, Endpoint: backup.Endpoint, Protocols: backup.Protocols,
		Limits: backup.Limits, Models: backup.Models, ModelProtocols: backup.ModelProtocols, Enabled: backup.Enabled,
	}
	for _, key := range backup.Keys {
		if key.ID == "" {
			return Channel{}, credentials{}, ErrRoute
		}
		entry := Key{ID: key.ID, Name: key.Name, Enabled: key.Enabled, authorization: key.Codex}
		if backup.Kind != ChannelKindCodex || key.Secret != "" {
			entry.Secret = &key.Secret
		}
		channel.Keys = append(channel.Keys, entry)
	}
	for _, header := range backup.Headers {
		channel.Headers = append(channel.Headers, Header{Name: header.Name, Value: &header.Value})
	}
	if len(backup.Parameters) != 0 {
		parameters := string(backup.Parameters)
		channel.Parameters = &parameters
	}
	if err := normalizeChannel(&channel); err != nil {
		return Channel{}, credentials{}, err
	}
	secrets, err := prepareChannelCredentials(&channel, credentials{})
	return channel, secrets, err
}

func (s *Service) planBackupModels(plan *RoutingBackupPlan, models []BackupModel, overwrite bool, sourceCurrency string, channels map[string]Channel, current map[string]Model) map[string]bool {
	seen := make(map[string]bool, len(models))
	changed := make(map[string]bool, len(models))
	for _, backup := range models {
		if seen[backup.ID] {
			plan.issue(backupModelsSection, backup.ID, "backup_duplicate_id", nil)
			continue
		}
		seen[backup.ID] = true
		old, exists := current[backup.ID]
		if exists && !overwrite {
			plan.ModelSkipped++
			continue
		}
		value := Model{
			Limits: backup.Limits, ID: backup.ID, DisplayName: backup.DisplayName, APIEnabled: backup.APIEnabled, InternalEnabled: backup.InternalEnabled, SubscriptionOnly: backup.SubscriptionOnly,
			AllRequestsPrompt: backup.AllRequestsPrompt, AgentPrompt: backup.AgentPrompt,
			ContextWindow: backup.ContextWindow, MaxOutput: backup.MaxOutputTokens, Modalities: backup.Modalities,
			Candidates: backup.Candidates, Automatic: backup.Automatic, Active: backup.Active, ActiveKeyID: backup.ActiveKeyID,
			Price: backup.Price,
		}
		for _, level := range backup.ReasoningLevels {
			value.ReasoningLevels = append(value.ReasoningLevels, ReasoningLevel(level))
		}
		if err := s.normalizeModel(&value); err != nil {
			plan.domainIssue(backupModelsSection, backup.ID, err)
			continue
		}
		if value.Price != nil && sourceCurrency != s.Config.BillingCurrency {
			plan.issue(backupModelsSection, backup.ID, "billing_currency_mismatch", map[string]string{
				"source_currency": sourceCurrency, "target_currency": s.Config.BillingCurrency,
			})
			continue
		}
		before := len(plan.Issues)
		seenTargets := make(map[Candidate]bool, len(value.Candidates))
		for index, target := range value.Candidates {
			if seenTargets[target] {
				plan.domainIssue(backupModelsSection, backup.ID, ErrRoute)
				break
			}
			seenTargets[target] = true
			if reason, params := backupTargetIssue(target, backupManualKey(value, index), channels); reason != "" {
				plan.issue(backupModelsSection, backup.ID, reason, params)
				break
			}
			if index == value.Active {
				value.setActiveKey(channels[target.ChannelID], target)
			}
		}
		if len(value.Candidates) == 0 {
			value.ActiveKeyID = ""
		}
		if len(plan.Issues) != before {
			continue
		}
		if exists && old.Active == value.Active && equalJSON(old, value) {
			plan.ModelSkipped++
			continue
		}
		plan.models = append(plan.models, backupModelWrite{value, old, exists})
		changed[backup.ID] = true
		if exists {
			plan.ModelUpdated++
		} else {
			plan.ModelCreated++
		}
	}
	return changed
}

func backupManualKey(model Model, index int) string {
	if !model.Automatic && index == model.Active && model.Candidates[index].KeyID == "" {
		return model.ActiveKeyID
	}
	return ""
}

func backupTargetIssue(target Candidate, keyID string, channels map[string]Channel) (string, map[string]string) {
	if target.KeyID != "" {
		keyID = target.KeyID
	}
	channel, exists := channels[target.ChannelID]
	switch {
	case !exists:
		return "backup_model_channel_missing", map[string]string{"channel_id": target.ChannelID}
	case !slices.Contains(channel.Models, target.Model):
		return "backup_model_upstream_missing", map[string]string{"channel_id": target.ChannelID, "upstream_model": target.Model}
	case keyID != "" && !hasKey(channel.Keys, keyID):
		return "backup_model_key_missing", map[string]string{"channel_id": target.ChannelID, "key_id": keyID}
	}
	return "", nil
}

func (p *RoutingBackupPlan) issue(section, id, reason string, params map[string]string) {
	p.Issues = append(p.Issues, BackupRoutingIssue{Section: section, ID: id, Reason: reason, Blocking: true, Params: params})
}

func (p *RoutingBackupPlan) domainIssue(section, id string, err error) {
	detail, ok := apperror.Details(err)
	if !ok {
		p.issue(section, id, "model_route_invalid", nil)
		return
	}
	p.issue(section, id, detail.Reason, detail.Params)
}

func (s *Service) ApplyBackupRouting(ctx context.Context, tx *ent.Tx, plan RoutingBackupPlan) error {
	for _, issue := range plan.Issues {
		if issue.Blocking {
			return ErrRoute
		}
	}
	for _, write := range plan.channels {
		if err := s.saveChannel(ctx, tx, write.value, write.secrets, write.exists); err != nil {
			return err
		}
	}
	for _, write := range plan.models {
		if err := saveModel(ctx, tx, &write.value, write.old, write.exists); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) WriteBackup(ctx context.Context, apply func(*ent.Tx) error) error {
	return s.writeRouting(ctx, &routingChange{all: true}, apply)
}
