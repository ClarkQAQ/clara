package relay

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/modelchannel"
	"clara/internal/apperror"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/id"
	"golang.org/x/net/http/httpguts"
)

var (
	ErrRoute               = apperror.New("model_route_invalid", "Invalid model route configuration")
	ErrPrice               = apperror.New("model_price_invalid", "Invalid model price configuration")
	ErrModel               = apperror.New("model_unavailable", "Select an available model and reasoning effort")
	ErrUpstreamUnavailable = apperror.New("model_upstream_unavailable", "The upstream or key is currently unavailable")
	ErrRevision            = apperror.New("model_revision_changed", "Model configuration changed. Refresh and try again.")
)

type Key struct {
	ID, Name           string
	Enabled, HasSecret bool
	Secret             *string `json:"-"`
	OAuthDraft         string  `json:"-"`
	AccountID          string  `json:"account_id,omitempty"`
	ExpiresAt          int64   `json:"expires_at,omitempty"`
	ReauthRequired     bool    `json:"reauth_required,omitempty"`
	authorization      *CodexAuthorization
}

type Header struct {
	Name  string
	Value *string `json:"-"`
}

type Channel struct {
	Limits                 runtimesettings.ChannelLimits `json:"limit_overrides,omitzero"`
	ID, Name, Endpoint     string
	Kind                   string `json:"kind,omitempty"`
	Protocols, Models      []string
	ModelProtocols         map[string]string `json:"model_protocols,omitempty"`
	Enabled, HasParameters bool
	Keys                   []Key
	Headers                []Header
	Parameters             *string `json:"-"`
}

type credentials struct {
	Keys       map[string]string
	Codex      map[string]CodexAuthorization `json:"codex,omitempty"`
	Headers    map[string]string
	Parameters map[string]json.RawMessage
}

type Candidate struct {
	ChannelID string `json:"channel_id"`
	Model     string `json:"upstream_model"`
	KeyID     string `json:"key_id,omitempty"`
}

type Price struct {
	Name           string               `json:"name,omitempty"`
	Currency       string               `json:"currency,omitempty"`
	Input          string               `json:"input"`
	CacheRead      string               `json:"cache_read,omitempty"`
	Output         string               `json:"output"`
	WeeklySchedule *WeeklyPriceSchedule `json:"weekly_schedule,omitempty"`
}

type ReasoningLevel struct {
	Level       string
	DisplayName string
}

func (l *ReasoningLevel) UnmarshalJSON(raw []byte) error {
	var stored struct {
		Level       string
		DisplayName *string
		APIValue    string
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return err
	}
	// Interpret previously saved API values as display names.
	name := stored.APIValue
	if stored.DisplayName != nil {
		name = *stored.DisplayName
	}
	*l = ReasoningLevel{Level: stored.Level, DisplayName: name}
	return nil
}

type Model struct {
	Limits                      runtimesettings.ModelLimits `json:"limit_overrides,omitzero"`
	ID, DisplayName             string
	AllRequestsPrompt           string `json:"all_requests_prompt,omitempty"`
	AgentPrompt                 string `json:"agent_prompt,omitempty"`
	APIEnabled, InternalEnabled bool
	SubscriptionOnly            bool `json:"subscription_only,omitempty"`
	ContextWindow, MaxOutput    int64
	Modalities, Efforts         []string
	ReasoningLevels             []ReasoningLevel `json:",omitempty"`
	Candidates                  []Candidate
	Automatic                   bool
	Active                      int    `json:"-"`
	ActiveKeyID                 string `json:"active_key_id,omitempty"`
	Revision                    int64  `json:"-"`
	Price                       *Price
	PriceVersion                int64 `json:"-"`
}

var (
	modelID      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,119}$`)
	currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
)

func endpoint(raw string) (*url.URL, error) {
	value, err := url.Parse(raw)
	if err != nil || value.Hostname() == "" || value.User != nil || value.RawQuery != "" || value.Fragment != "" || (value.Scheme != "http" && value.Scheme != "https") {
		return nil, ErrRoute
	}
	return value, nil
}

func baseURL(raw string) string {
	raw = strings.TrimRight(raw, "/")
	if !strings.HasSuffix(raw, "/v1") {
		raw += "/v1"
	}
	return raw
}

func ValidHeader(name string) bool {
	switch name {
	case "Connection", "Proxy-Connection", "Proxy-Authorization", "Keep-Alive", "Transfer-Encoding", "Upgrade", "Trailer", "Te", "Content-Length", "Expect", "Accept-Encoding":
		return false
	}
	return httpguts.ValidHeaderFieldName(name)
}

func protectedParameter(name string) bool {
	switch name {
	case "model", "stream", "stream_options", "input", "messages", "previous_response_id", "max_output_tokens", "max_tokens", "max_completion_tokens":
		return true
	default:
		return false
	}
}

type routingChange struct {
	models  []string
	channel string
	all     bool
}

func (s *Service) writeRouting(ctx context.Context, changed *routingChange, apply func(*ent.Tx) error) error {
	s.routing.mu.Lock()
	defer s.routing.mu.Unlock()
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.DB.LockInstallation(ctx, tx); err != nil {
			return err
		}
		return apply(tx)
	}); err != nil {
		return err
	}
	if changed != nil && s.routing.catalog != nil {
		if changed.all {
			s.routing.models.InvalidateAll()
			s.routing.channels.InvalidateAll()
			s.routing.catalog.InvalidateAll()
			return nil
		}
		for _, id := range changed.models {
			s.routing.models.Invalidate(id)
		}
		if len(changed.models) > 0 {
			s.routing.catalog.InvalidateAll()
		}
		if changed.channel != "" {
			s.routing.channels.Invalidate(changed.channel)
		}
	}
	return nil
}

func (s *Service) Channels(ctx context.Context) ([]Channel, error) {
	rows, err := s.DB.ModelChannel.Query().Select(modelchannel.FieldID, modelchannel.FieldConfig).All(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b *ent.ModelChannel) int { return cmp.Compare(a.ID, b.ID) })
	var channels []Channel
	for _, row := range rows {
		value, err := decodeChannel(row)
		if err != nil {
			return nil, err
		}
		channels = append(channels, value)
	}
	return channels, nil
}

func decodeChannel(row *ent.ModelChannel) (Channel, error) {
	var value Channel
	err := json.Unmarshal([]byte(row.Config), &value)
	return value, err
}

type channelSnapshot struct {
	config     Channel
	ciphertext []byte
}

func loadChannel(ctx context.Context, client *ent.Client, key string) (*channelSnapshot, error) {
	row, err := client.ModelChannel.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	value, err := decodeChannel(row)
	return &channelSnapshot{config: value, ciphertext: row.Credentials}, err
}

func (s *Service) channel(ctx context.Context, client *ent.Client, key string) (Channel, credentials, error) {
	value, err := loadChannel(ctx, client, key)
	if value == nil {
		return Channel{}, credentials{Keys: map[string]string{}, Headers: map[string]string{}}, err
	}
	if err != nil {
		return value.config, credentials{}, err
	}
	secret, err := s.decryptChannelCredentials(key, value.ciphertext)
	return value.config, secret, err
}

func (s *Service) decryptChannelCredentials(key string, ciphertext []byte) (credentials, error) {
	secret := credentials{Keys: map[string]string{}, Headers: map[string]string{}}
	if len(ciphertext) == 0 {
		return secret, nil
	}
	raw, err := s.key.OpenText("model-channel:"+key, ciphertext)
	if err != nil {
		return secret, err
	}
	err = json.Unmarshal([]byte(raw), &secret)
	return secret, err
}

func (s *Service) PutChannel(ctx context.Context, actor audit.Actor, value Channel) (Channel, error) {
	value.Keys = slices.Clone(value.Keys)
	value.Headers = slices.Clone(value.Headers)
	if err := normalizeChannel(&value); err != nil {
		return Channel{}, err
	}
	if value.ID == "" {
		value.ID = id.New("model_channel")
	}
	changed := routingChange{channel: value.ID}
	drafts, err := s.claimCodexDrafts(actor.Identity, &value)
	if err != nil {
		return Channel{}, err
	}
	err = s.writeRouting(ctx, &changed, func(tx *ent.Tx) error {
		old, previous, err := s.channel(ctx, tx.Client(), value.ID)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		found := err == nil
		var before any
		if found {
			if old.Kind != value.Kind {
				return ErrRoute
			}
			before = old
			// Clients predating per-model protocols omit the map. An empty map clears it.
			if value.ModelProtocols == nil && len(value.Protocols) > 1 {
				value.ModelProtocols = maps.Clone(old.ModelProtocols)
				maps.DeleteFunc(value.ModelProtocols, func(model, protocol string) bool {
					return !slices.Contains(value.Models, model) || !slices.Contains(value.Protocols, protocol)
				})
			}
		}
		next, err := prepareChannelCredentials(&value, previous)
		if err != nil {
			return err
		}
		if err := s.saveChannel(ctx, tx, value, next, found); err != nil {
			return err
		}
		if slices.ContainsFunc(old.Models, func(model string) bool { return !slices.Contains(value.Models, model) }) ||
			slices.ContainsFunc(old.Keys, func(key Key) bool { return !hasKey(value.Keys, key.ID) }) {
			changed.models, err = pruneChannelReferences(ctx, tx, actor, value)
			if err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, actor, "model_channel.put", value.ID, before, value, map[string]bool{
			"keys_changed": !equalJSON(previous.Keys, next.Keys) || !maps.Equal(previous.Codex, next.Codex), "headers_changed": !equalJSON(previous.Headers, next.Headers),
			"parameters_changed": !equalJSON(previous.Parameters, next.Parameters),
		})
	})
	s.releaseCodexDrafts(drafts, err == nil)
	return value, err
}

func normalizeChannel(value *Channel) error {
	if err := value.Limits.Apply(value.Limits.Entries()); err != nil {
		return err
	}
	value.Name = strings.TrimSpace(value.Name)
	switch value.Kind {
	case ChannelKindCodex:
		value.Endpoint = CodexEndpoint
		value.Protocols = []string{"responses"}
	case "":
	default:
		return ErrRoute
	}
	if _, err := endpoint(value.Endpoint); err != nil {
		return err
	}
	if value.Name == "" || len(value.Name) > 120 || len(value.Models) == 0 || len(value.Models) > 500 || len(value.Keys) > 50 || len(value.Headers) > 50 || len(value.Protocols) == 0 {
		return ErrRoute
	}
	for _, p := range value.Protocols {
		if p != "responses" && p != "completions" {
			return ErrRoute
		}
	}
	value.Protocols = unique(value.Protocols)
	value.Models = unique(value.Models)
	for _, m := range value.Models {
		if strings.TrimSpace(m) != m || m == "" || len(m) > 255 {
			return ErrRoute
		}
	}
	for model, protocol := range value.ModelProtocols {
		if !slices.Contains(value.Models, model) || !slices.Contains(value.Protocols, protocol) {
			return ErrRoute
		}
	}
	if len(value.Protocols) == 1 {
		value.ModelProtocols = nil
	}
	return nil
}

func prepareChannelCredentials(value *Channel, previous credentials) (credentials, error) {
	next, err := channelCredentials(value, previous)
	if err != nil {
		return credentials{}, err
	}
	if value.Parameters != nil {
		raw := strings.TrimSpace(*value.Parameters)
		next.Parameters = nil
		if raw != "" && (len(raw) > 65536 || json.Unmarshal([]byte(raw), &next.Parameters) != nil || next.Parameters == nil) {
			return credentials{}, ErrRoute
		}
	}
	for name := range next.Parameters {
		if protectedParameter(name) {
			return credentials{}, apperror.Wrap(ErrRoute, "model_gateway_header_managed", fmt.Sprintf("Header %s is managed by the gateway", name), nil)
		}
	}
	value.Parameters = nil
	value.HasParameters = len(next.Parameters) > 0
	return next, nil
}

func (c credentials) hasValues() bool {
	return len(c.Keys)+len(c.Codex)+len(c.Headers)+len(c.Parameters) > 0
}

func (s *Service) saveChannel(ctx context.Context, tx *ent.Tx, value Channel, next credentials, exists bool) error {
	var encrypted []byte
	if next.hasValues() {
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		encrypted, err = s.key.SealText("model-channel:"+value.ID, string(raw))
		if err != nil {
			return err
		}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if !exists {
		return tx.ModelChannel.Create().SetID(value.ID).SetConfig(string(raw)).SetCredentials(encrypted).Exec(ctx)
	}
	update := tx.ModelChannel.UpdateOneID(value.ID).SetConfig(string(raw))
	if encrypted == nil {
		return update.ClearCredentials().Exec(ctx)
	}
	return update.SetCredentials(encrypted).Exec(ctx)
}

func channelCredentials(value *Channel, previous credentials) (credentials, error) {
	if len(value.Keys) > 50 || len(value.Headers) > 50 {
		return credentials{}, ErrRoute
	}
	next := credentials{Keys: map[string]string{}, Headers: map[string]string{}, Parameters: previous.Parameters}
	if value.Kind == ChannelKindCodex {
		next.Codex = make(map[string]CodexAuthorization)
	}
	for i := range value.Keys {
		entry := &value.Keys[i]
		if entry.ID == "" {
			entry.ID = id.New("model_key")
		}
		if len(entry.ID) > 120 || len(entry.Name) > 120 || strings.TrimSpace(entry.Name) == "" {
			return credentials{}, ErrRoute
		}
		if value.Kind == ChannelKindCodex {
			if _, duplicate := next.Codex[entry.ID]; duplicate || entry.Secret != nil {
				return credentials{}, ErrRoute
			}
			grant := previous.Codex[entry.ID]
			if entry.authorization != nil {
				grant = *entry.authorization
			}
			if !grant.valid() {
				return credentials{}, ErrCodexReauthRequired
			}
			entry.setCodex(grant)
			next.Codex[entry.ID] = grant
			continue
		}
		if entry.OAuthDraft != "" || entry.authorization != nil {
			return credentials{}, ErrRoute
		}
		entry.AccountID, entry.ExpiresAt, entry.ReauthRequired = "", 0, false
		if _, ok := next.Keys[entry.ID]; ok {
			return credentials{}, ErrRoute
		}
		text := previous.Keys[entry.ID]
		if entry.Secret != nil {
			text = *entry.Secret
		}
		if len(text) > 4096 || !httpguts.ValidHeaderFieldValue(text) {
			return credentials{}, ErrRoute
		}
		entry.HasSecret = text != ""
		if entry.Enabled && !entry.HasSecret {
			return credentials{}, ErrRoute
		}
		entry.Secret = nil
		next.Keys[entry.ID] = text
	}
	for i := range value.Headers {
		header := &value.Headers[i]
		header.Name = http.CanonicalHeaderKey(strings.TrimSpace(header.Name))
		if !ValidHeader(header.Name) {
			return credentials{}, ErrRoute
		}
		if _, ok := next.Headers[header.Name]; ok {
			return credentials{}, ErrRoute
		}
		text, known := previous.Headers[header.Name]
		if header.Value != nil {
			text, known = *header.Value, true
		}
		if !known || len(text) > 8192 || !httpguts.ValidHeaderFieldValue(text) || (header.Name == "Host" && (text == "" || !httpguts.ValidHostHeader(text))) {
			return credentials{}, ErrRoute
		}
		header.Value = nil
		next.Headers[header.Name] = text
	}
	return next, nil
}

func (m Model) Levels() []ReasoningLevel {
	if len(m.ReasoningLevels) > 0 {
		return m.ReasoningLevels
	}
	levels := make([]ReasoningLevel, 0, len(m.Efforts))
	for _, effort := range m.Efforts {
		levels = append(levels, ReasoningLevel{Level: effort})
	}
	return levels
}

var effortOrder = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

func normalizeEfforts(m *Model) error {
	levels := m.Levels()
	byLevel := map[string]ReasoningLevel{}
	for _, level := range levels {
		level.DisplayName = strings.TrimSpace(level.DisplayName)
		if !slices.Contains(effortOrder, level.Level) || len(level.DisplayName) > 128 {
			return ErrRoute
		}
		if _, exists := byLevel[level.Level]; exists {
			if len(m.ReasoningLevels) > 0 {
				return ErrRoute
			}
			continue
		}
		byLevel[level.Level] = level
	}
	m.Efforts = nil
	m.ReasoningLevels = nil
	for _, key := range effortOrder {
		if level, ok := byLevel[key]; ok {
			m.Efforts = append(m.Efforts, key)
			m.ReasoningLevels = append(m.ReasoningLevels, level)
		}
	}
	return nil
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func unique(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	return out
}

func (c Channel) supports(candidate Candidate) bool {
	return slices.Contains(c.Models, candidate.Model) && (candidate.KeyID == "" || hasKey(c.Keys, candidate.KeyID))
}

func (m *Model) pruneChannel(channel Channel) bool {
	active, previousKey := -1, m.ActiveKeyID
	kept := make([]Candidate, 0, len(m.Candidates))
	for index, candidate := range m.Candidates {
		if candidate.ChannelID == channel.ID && !channel.supports(candidate) {
			continue
		}
		if index == m.Active {
			active = len(kept)
			if candidate.ChannelID == channel.ID {
				m.setActiveKey(channel, candidate)
			}
		}
		kept = append(kept, candidate)
	}
	if len(kept) == len(m.Candidates) {
		return m.ActiveKeyID != previousKey
	}
	m.Candidates = kept
	switch {
	case len(kept) == 0:
		m.Active, m.ActiveKeyID = 0, ""
		m.APIEnabled, m.InternalEnabled = false, false
	case active < 0:
		m.Active, m.ActiveKeyID = 0, kept[0].KeyID
	default:
		m.Active = active
	}
	return true
}

func pruneChannelReferences(ctx context.Context, tx *ent.Tx, actor audit.Actor, channel Channel) ([]string, error) {
	models, err := managedModels(ctx, tx.Client())
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, old := range models {
		value := old
		if !value.pruneChannel(channel) {
			continue
		}
		if err := saveModel(ctx, tx, &value, old, true); err != nil {
			return nil, err
		}
		if err := audit.Record(ctx, tx, actor, "model.put", value.ID, modelAudit(old), modelAudit(value), map[string]string{"channel_id": channel.ID}); err != nil {
			return nil, err
		}
		changed = append(changed, value.ID)
	}
	return changed, nil
}

func hasKey(keys []Key, id string) bool {
	return slices.ContainsFunc(keys, func(key Key) bool { return key.ID == id })
}

func channelConfig(ctx context.Context, client *ent.Client, id string) (Channel, error) {
	row, err := client.ModelChannel.Query().Where(modelchannel.IDEQ(id)).Select(modelchannel.FieldConfig).Only(ctx)
	if err != nil {
		return Channel{}, err
	}
	return decodeChannel(row)
}

func (s *Service) RevealChannelValue(ctx context.Context, actor audit.Actor, channelID, keyID, header string) (string, error) {
	if (keyID == "") == (header == "") {
		return "", ErrRoute
	}
	var value string
	err := s.writeRouting(ctx, nil, func(tx *ent.Tx) error {
		_, secrets, err := s.channel(ctx, tx.Client(), channelID)
		if err != nil {
			return err
		}
		var found bool
		details := map[string]string{}
		if keyID != "" {
			value, found = secrets.Keys[keyID]
			details["key_id"] = keyID
		} else {
			header = http.CanonicalHeaderKey(header)
			value, found = secrets.Headers[header]
			details["header_name"] = header
		}
		if !found {
			return &ent.NotFoundError{}
		}
		return audit.Record(ctx, tx, actor, "model_channel.value.reveal", channelID, nil, nil, details)
	})
	if err != nil {
		return "", err
	}
	return value, nil
}

func (s *Service) RevealChannelValues(ctx context.Context, actor audit.Actor, channelID string) (keys, headers map[string]string, err error) {
	err = s.writeRouting(ctx, nil, func(tx *ent.Tx) error {
		_, secrets, err := s.channel(ctx, tx.Client(), channelID)
		if err != nil {
			return err
		}
		keys, headers = secrets.Keys, secrets.Headers
		return audit.Record(ctx, tx, actor, "model_channel.value.reveal", channelID, nil, nil, map[string]int{
			"key_count": len(keys), "header_count": len(headers),
		})
	})
	if err != nil {
		return nil, nil, err
	}
	return keys, headers, nil
}

func (s *Service) DeleteChannel(ctx context.Context, actor audit.Actor, id string) error {
	changed := routingChange{channel: id}
	return s.writeRouting(ctx, &changed, func(tx *ent.Tx) error {
		value, err := channelConfig(ctx, tx.Client(), id)
		if err != nil {
			return err
		}
		changed.models, err = pruneChannelReferences(ctx, tx, actor, Channel{ID: id})
		if err != nil {
			return err
		}
		if err := tx.ModelChannel.DeleteOneID(id).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "model_channel.delete", id, value, nil, nil)
	})
}

type storedModel struct {
	Model
	ActiveIndex int `json:"active_index"`
}

func decodeModel(row *ent.ManagedModel) (Model, error) {
	value := storedModel{Model: Model{Revision: row.Revision, PriceVersion: row.PriceVersion}}
	if row.Active {
		value.ActiveIndex = 1
	}
	err := json.Unmarshal([]byte(row.Config), &value)
	value.Active = value.ActiveIndex
	return value.Model, err
}

func modelConfig(ctx context.Context, client *ent.Client, id string) (Model, error) {
	row, err := client.ManagedModel.Get(ctx, id)
	if err != nil {
		return Model{}, err
	}
	return decodeModel(row)
}

func (s *Service) Managed(ctx context.Context) ([]Model, error) {
	return managedModels(ctx, s.DB.Client)
}

func managedModels(ctx context.Context, client *ent.Client) ([]Model, error) {
	rows, err := client.ManagedModel.Query().All(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b *ent.ManagedModel) int { return cmp.Compare(a.ID, b.ID) })
	var models []Model
	for _, row := range rows {
		value, err := decodeModel(row)
		if err != nil {
			return nil, err
		}
		models = append(models, value)
	}
	return models, nil
}

func (s *Service) PutModel(ctx context.Context, actor audit.Actor, value Model) (Model, error) {
	preserveWeeklySchedule := value.Price != nil && value.Price.WeeklySchedule == nil
	if err := s.normalizeModel(&value); err != nil {
		return Model{}, err
	}
	err := s.writeRouting(ctx, &routingChange{models: []string{value.ID}}, func(tx *ent.Tx) error {
		old, err := modelConfig(ctx, tx.Client(), value.ID)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		found := err == nil
		var before any
		if found {
			before = modelAudit(old)
		}
		if value.Revision != old.Revision {
			return ErrRevision
		}
		seen := map[Candidate]bool{}
		for index, candidate := range value.Candidates {
			if seen[candidate] {
				return ErrRoute
			}
			seen[candidate] = true
			channel, err := channelConfig(ctx, tx.Client(), candidate.ChannelID)
			if err != nil {
				return err
			}
			if !channel.supports(candidate) {
				return ErrRoute
			}
			if index == value.Active {
				value.setActiveKey(channel, candidate)
			}
		}
		if len(value.Candidates) == 0 {
			value.ActiveKeyID = ""
		}

		if value.Price != nil && old.Price != nil {
			if preserveWeeklySchedule {
				value.Price.WeeklySchedule = old.Price.WeeklySchedule
			}
			if value.Price.Name == "" {
				value.Price.Name = old.Price.Name
			}
		}
		if err := saveModel(ctx, tx, &value, old, found); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "model.put", value.ID, before, modelAudit(value), nil)
	})
	return value, err
}

func (m *Model) setActiveKey(channel Channel, candidate Candidate) {
	if candidate.KeyID != "" {
		m.ActiveKeyID = candidate.KeyID
	}
	if !hasKey(channel.Keys, m.ActiveKeyID) {
		m.ActiveKeyID = ""
	}
}

func (s *Service) normalizeModel(value *Model) error {
	if err := value.Limits.Apply(value.Limits.Entries()); err != nil {
		return ErrRoute
	}
	value.DisplayName = strings.TrimSpace(value.DisplayName)
	if !modelID.MatchString(value.ID) || len(value.DisplayName) > 120 || value.ContextWindow < 0 || value.MaxOutput < 0 ||
		(value.ContextWindow > 0 && value.MaxOutput >= value.ContextWindow) || len(value.Candidates) > 32 || value.Active < 0 ||
		(len(value.Candidates) > 0 && value.Active >= len(value.Candidates)) ||
		(len(value.Candidates) == 0 && (value.Active != 0 || value.APIEnabled || value.InternalEnabled)) {
		return ErrRoute
	}
	for _, modality := range value.Modalities {
		if !slices.Contains([]string{"text", "image", "audio", "file", "video"}, modality) {
			return ErrRoute
		}
	}
	value.Modalities = unique(value.Modalities)
	if len(value.Modalities) == 0 {
		value.Modalities = []string{"text", "image"}
	}
	if err := normalizeEfforts(value); err != nil {
		return err
	}
	if price := value.Price; price != nil {
		if !validPrice(price.Input, price.CacheRead, price.Output) {
			return apperror.Wrap(ErrPrice, "model_base_price_invalid", "Invalid base unit price format", nil)
		}
		schedule, err := normalizeWeeklyPriceSchedule(price.WeeklySchedule)
		if err != nil {
			return err
		}
		current := *price
		current.Name = strings.TrimSpace(current.Name)
		if !validPriceName(current.Name) {
			return apperror.Wrap(ErrPrice, "model_default_price_name_invalid", "Invalid default price name", nil)
		}
		current.Currency = s.Config.BillingCurrency
		current.WeeklySchedule = schedule
		value.Price = &current
	}
	return nil
}

func saveModel(ctx context.Context, tx *ent.Tx, value *Model, old Model, exists bool) error {
	value.PriceVersion = old.PriceVersion
	if !equalJSON(old.Price, value.Price) {
		value.PriceVersion = 0
		if value.Price != nil {
			raw, err := json.Marshal(value.Price)
			if err != nil {
				return err
			}
			price, err := tx.ModelPrice.Create().SetModelID(value.ID).SetPrice(string(raw)).Save(ctx)
			if err != nil {
				return err
			}
			value.PriceVersion = price.ID
		}
	}
	value.Revision = old.Revision + 1
	raw, err := json.Marshal(storedModel{Model: *value, ActiveIndex: value.Active})
	if err != nil {
		return err
	}
	if exists {
		return tx.ManagedModel.UpdateOneID(value.ID).SetConfig(string(raw)).SetActive(value.Active != 0).
			SetRevision(value.Revision).SetPriceVersion(value.PriceVersion).Exec(ctx)
	}
	return tx.ManagedModel.Create().SetID(value.ID).SetConfig(string(raw)).SetActive(value.Active != 0).
		SetRevision(value.Revision).SetPriceVersion(value.PriceVersion).Exec(ctx)
}

func modelAudit(value Model) any {
	return struct {
		Model
		Active       int
		PriceVersion int64
	}{value, value.Active, value.PriceVersion}
}

func (s *Service) DeleteModel(ctx context.Context, actor audit.Actor, id string) error {
	return s.writeRouting(ctx, &routingChange{models: []string{id}}, func(tx *ent.Tx) error {
		old, err := modelConfig(ctx, tx.Client(), id)
		if err != nil {
			return err
		}
		if err := tx.ManagedModel.DeleteOneID(id).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "model.delete", id, modelAudit(old), nil, nil)
	})
}
