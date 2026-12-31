// Package toolchannel manages account-selected Cloud tool providers.
package toolchannel

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	ent "clara/ent/cloud"
	row "clara/ent/cloud/toolchannel"
	"clara/internal/apperror"
	"clara/internal/secret"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/media/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/tool/asr"
	"clara/pkg/tool/audio"
	"clara/pkg/tool/tts"
	"clara/pkg/util/id"
)

const (
	MCP      = "mcp"
	Search   = "search"
	Speech   = "speech"
	Document = "document"
	Image    = "image"
	ASR      = "asr"
)

var (
	ErrUnavailable = apperror.New("tool_channel_unavailable", "This tool is unavailable for the account")
	ErrInvalid     = apperror.New("tool_channel_invalid", "Invalid tool channel settings")
	ErrChanged     = apperror.New("tool_channel_changed", "The tool channel has changed. Reload and try again.")
	ErrInUse       = apperror.New("tool_channel_in_use", "Remove this channel from base rights and subscription tiers before deleting it")
)

type Channel struct {
	defaults       *runtimesettings.Limits
	MCPTransport   string                     `json:"mcp_transport,omitempty"`
	MCPTools       []MCPTool                  `json:"mcp_tools,omitempty"`
	Model          string                     `json:"model,omitempty"`
	Limits         runtimesettings.ToolLimits `json:"limit_overrides,omitzero"`
	ID             string                     `json:"id"`
	Revision       int64                      `json:"revision"`
	Name           string                     `json:"name"`
	Kind           string                     `json:"kind"`
	Provider       string                     `json:"provider"`
	Endpoint       string                     `json:"endpoint"`
	Enabled        bool                       `json:"enabled"`
	Price          string                     `json:"price"`
	HasSecret      bool                       `json:"has_secret,omitempty"`
	Secret         string                     `json:"-"`
	FetchEnabled   bool                       `json:"fetch_enabled,omitempty"`
	FetchPrice     string                     `json:"fetch_price,omitempty"`
	Voice          runtimesettings.Speech     `json:"voice,omitzero"`
	WSURL          string                     `json:"ws_url,omitempty"`
	FilterMarkdown bool                       `json:"filter_markdown,omitempty"`
}

// EffectiveLimits uses the system snapshot taken at channel selection.
// Only explicit overrides are exposed to the editor and backups.
func (c Channel) EffectiveLimits() runtimesettings.ToolLimits {
	c.migrateSpeechTimeout()
	if c.defaults == nil {
		return c.Limits.Effective()
	}
	return c.Limits.Effective(*c.defaults)
}

// LegacySpeechTimeout ignores the ten-minute value automatically written by
// older editors. An explicit limit_overrides entry, even ten minutes, wins.
func LegacySpeechTimeout(value time.Duration) time.Duration {
	if value == 10*time.Minute {
		return 0
	}
	return value
}

func (c *Channel) migrateSpeechTimeout() {
	if c.Kind == Speech {
		c.Limits.SpeechTimeout = cmp.Or(c.Limits.SpeechTimeout, LegacySpeechTimeout(c.Voice.RequestTimeout))
		c.Voice.RequestTimeout = 0
	}
}

func (c Channel) ASRConfig() asr.Config {
	return asr.Config{Provider: c.Provider, Model: c.Model, Endpoint: c.Endpoint, Secret: c.Secret, Timeout: c.EffectiveLimits().ASRTimeout}
}

func (c Channel) SpeechConfig() tts.Config {
	limits := c.EffectiveLimits()
	voice := audio.VoiceConfig(c.Voice)
	voice.RequestTimeout = limits.SpeechTimeout
	return tts.Config{
		ID: c.ID, Revision: c.Revision, Provider: c.Provider, Model: c.Model, Endpoint: c.Endpoint,
		Secret: c.Secret, WSURL: c.WSURL, FilterMarkdown: c.FilterMarkdown, Voice: voice,

		Discovery: mediaconfig.SpeechAddresses(),
	}
}

type Service struct {
	Settings *runtimesettings.Store
	Wallet   billing.Service
	Secrets  *secret.Box
}

func validURL(address string, websocket bool) bool {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.Fragment != "" {
		return false
	}
	if websocket && (u.Scheme == "ws" || u.Scheme == "wss") {
		return true
	}
	return (u.Scheme == "http" || u.Scheme == "https") && (websocket || (u.RawQuery == "" && !u.ForceQuery))
}

func (c *Channel) normalize() error {
	c.migrateSpeechTimeout()
	if c.Limits.ForKind(c.Kind) != c.Limits || c.Limits.Apply(c.Limits.Entries()) != nil {
		return ErrInvalid
	}
	c.Name = strings.TrimSpace(c.Name)
	c.Endpoint = strings.TrimSpace(c.Endpoint)
	if c.Kind != MCP {
		c.Endpoint = strings.TrimRight(c.Endpoint, "/")
		c.MCPTools = nil
		c.MCPTransport = ""
	}
	c.Price = strings.TrimSpace(c.Price)
	if c.Price == "" {
		c.Price = "0"
	}
	if c.Provider == "sdcpp" || c.Provider == "audiocpp" {
		c.Model = strings.TrimSpace(c.Model)
		c.Endpoint = strings.TrimSuffix(c.Endpoint, "/v1")
		if c.Provider == "audiocpp" && c.Model == "" {
			return apperror.Wrap(ErrInvalid, "audio_model_required", "Provide a registered audio model ID", nil)
		}
	} else {
		c.Model = ""
	}
	if c.Provider == "deepseek" {
		if c.Endpoint == "" {
			c.Endpoint = "https://api.deepseek.com"
		}
		c.Endpoint = strings.TrimSuffix(c.Endpoint, "/v1")
		if c.Enabled && !c.HasSecret {
			return apperror.Wrap(ErrInvalid, "tool_channel_key_required", "A DeepSeek API key is required", nil)
		}
	}
	if c.Name == "" || (c.Kind != MCP && !validURL(c.Endpoint, false)) || !billing.ValidTokenPrice(c.Price) {
		return ErrInvalid
	}
	if c.Kind != Search {
		c.FetchPrice = ""
		c.FetchEnabled = false
	}
	if c.Kind != Speech {
		c.Voice = runtimesettings.Speech{}
		c.WSURL = ""
		c.FilterMarkdown = false
	}
	switch c.Kind {
	case MCP:
		return c.normalizeMCP()
	case Search:
		if c.Provider != "deepseek" && c.Provider != "openserp" {
			return ErrInvalid
		}
		if c.FetchPrice == "" {
			c.FetchPrice = "0"
		}
		if !billing.ValidTokenPrice(c.FetchPrice) {
			return ErrInvalid
		}
	case Speech:
		c.WSURL = strings.TrimSpace(c.WSURL)
		switch c.Provider {
		case "deepseek":
			c.WSURL = ""
			if len(c.Voice.Voices) == 0 {
				c.Voice.Voices = []audio.Voice{{Alias: "海星", ID: "stella"}, {Alias: "暗潮", ID: "tide"}}
			}
			for _, v := range c.Voice.Voices {
				if v.ID != "stella" && v.ID != "tide" {
					return ErrInvalid
				}
			}
		case "audiocpp":
			c.WSURL = ""
			c.FilterMarkdown = false
			if len(c.Voice.Voices) == 0 {
				c.Voice.Voices = []audio.Voice{{Alias: "default"}}
			}
		case "breeze":
			c.FilterMarkdown = false
			if c.WSURL != "" && !validURL(c.WSURL, true) {
				return ErrInvalid
			}
			if c.Enabled && len(c.Voice.Voices) == 0 {
				return apperror.Wrap(ErrInvalid, "tool_channel_voice_required", "Add a voice before enabling speech", nil)
			}
		default:
			return ErrInvalid
		}
		if err := c.Voice.NormalizeFor(c.Provider); err != nil {
			return err
		}
	case ASR:
		if c.Provider != "deepseek" && c.Provider != "audiocpp" {
			return ErrInvalid
		}
	case Image:
		if c.Provider != "sdcpp" {
			return ErrInvalid
		}
	case Document:
		if c.Provider != "deepseek" {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

func decode(r *ent.ToolChannel) (Channel, error) {
	var c Channel
	if err := json.Unmarshal(r.Config, &c); err != nil {
		return Channel{}, err
	}
	c.ID, c.Kind, c.Revision, c.HasSecret = r.ID, r.Kind, r.Revision, len(r.Credentials) > 0
	c.migrateSpeechTimeout()
	return c, nil
}

func (s *Service) open(c *Channel, r *ent.ToolChannel) error {
	if !c.HasSecret {
		return nil
	}
	var err error
	c.Secret, err = s.Secrets.OpenText("tool-channel:"+r.ID, r.Credentials)
	return err
}

func (s *Service) List(ctx context.Context) ([]Channel, error) {
	rows, err := s.Wallet.DB.ToolChannel.Query().Order(ent.Asc(row.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	channels := make([]Channel, 0, len(rows))
	for _, r := range rows {
		c, err := decode(r)
		if err != nil {
			return nil, err
		}
		channels = append(channels, c)
	}
	return channels, nil
}

// Enabled reads only the channels referenced by the requested entitlements.
func Enabled(ctx context.Context, db *ent.Client, ids []string) (map[string]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := db.ToolChannel.Query().Where(row.IDIn(ids...)).Select(row.FieldID, row.FieldConfig).All(ctx)
	if err != nil {
		return nil, err
	}
	active := make(map[string]bool, len(rows))
	for _, r := range rows {
		var c struct{ Enabled bool }
		if err := json.Unmarshal(r.Config, &c); err != nil {
			return nil, err
		}
		active[r.ID] = c.Enabled
	}
	return active, nil
}

func (s *Service) Put(ctx context.Context, actor audit.Actor, c Channel, key *string) (Channel, error) {
	err := s.Wallet.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.Wallet.DB.LockInstallation(ctx, tx); err != nil {
			return err
		}
		var before *Channel
		var credentials []byte
		if c.ID == "" {
			if c.Revision != 0 {
				return ErrChanged
			}
			c.ID = id.New("tool")
		} else {
			old, err := tx.ToolChannel.Get(ctx, c.ID)
			if ent.IsNotFound(err) {
				return ErrChanged
			}
			if err != nil {
				return err
			}
			if c.Revision != old.Revision {
				return ErrChanged
			}
			prev, err := decode(old)
			if err != nil {
				return err
			}
			if prev.Kind != c.Kind || prev.Provider != c.Provider {
				return ErrInvalid
			}
			before = &prev
			credentials = old.Credentials
		}
		if key != nil {
			credentials = nil
			if v := strings.TrimSpace(*key); v != "" && (c.Provider == "deepseek" || c.Kind == Image || c.Kind == MCP) {
				if c.Kind == MCP {
					if _, err := mcpHeaders(v); err != nil {
						return err
					}
				}
				var err error
				credentials, err = s.Secrets.SealText("tool-channel:"+c.ID, v)
				if err != nil {
					return err
				}
			}
		}
		c.Revision++
		c.Secret = ""
		c.HasSecret = len(credentials) > 0
		if err := c.normalize(); err != nil {
			return err
		}
		if err := save(ctx, tx, c, credentials); err != nil {
			return err
		}
		action := "tool_channel.create"
		if before != nil {
			action = "tool_channel.update"
		}
		return audit.Record(ctx, tx, actor, action, c.ID, before, c, nil)
	})
	return c, err
}

func save(ctx context.Context, tx *ent.Tx, c Channel, credentials []byte) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return tx.ToolChannel.Create().SetID(c.ID).SetKind(c.Kind).SetRevision(c.Revision).SetConfig(raw).SetCredentials(credentials).
		OnConflictColumns(row.FieldID).UpdateNewValues().Exec(ctx)
}

func (s *Service) Delete(ctx context.Context, actor audit.Actor, key string, rev int64) error {
	return s.Wallet.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.Wallet.DB.LockInstallation(ctx, tx); err != nil {
			return err
		}
		catalog, err := s.Wallet.CatalogInTx(ctx, tx, true)
		if err != nil {
			return err
		}
		refs, err := catalog.ToolReferences()
		if err != nil {
			return err
		}
		if refs[key] != "" {
			return ErrInUse
		}
		r, err := tx.ToolChannel.Get(ctx, key)
		if ent.IsNotFound(err) {
			return ErrChanged
		}
		if err != nil {
			return err
		}
		if r.Revision != rev {
			return ErrChanged
		}
		c, err := decode(r)
		if err != nil {
			return err
		}
		if err := tx.ToolChannel.DeleteOne(r).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "tool_channel.delete", key, c, nil, nil)
	})
}

func (s *Service) rights(ctx context.Context, account string) (billing.Rights, error) {
	if s == nil {
		return billing.Rights{}, nil
	}
	return billing.ResolveRights(ctx, s.Wallet.DB.Client, account, time.Now().UnixMilli())
}

func (s *Service) selected(ctx context.Context, rights billing.Rights, kind string) (map[string]Channel, error) {
	var ids []string
	add := func(k string, r *billing.ToolRight) {
		if r != nil && r.ChannelID != "" && (kind == "" || k == kind) {
			ids = append(ids, r.ChannelID)
		}
	}
	add(Search, &rights.Search)
	add(Speech, &rights.Speech)
	add(Document, &rights.Document)
	add(Image, &rights.Image)
	add(ASR, rights.ASR)
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.Wallet.DB.ToolChannel.Query().Where(row.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	defaults := s.Settings.Limits()
	available := make(map[string]Channel, len(rows))
	for _, r := range rows {
		c, err := decode(r)
		if err != nil {
			return nil, err
		}
		if !c.Enabled {
			continue
		}
		if kind != "" {
			if err := s.open(&c, r); err != nil {
				return nil, err
			}
		}
		c.defaults = &defaults
		available[c.Kind] = c
	}
	return available, nil
}

// Available is for tool discovery and never includes credentials.
func (s *Service) Available(ctx context.Context, account string) (map[string]Channel, error) {
	rights, err := s.rights(ctx, account)
	if err != nil {
		return nil, err
	}
	return s.selected(ctx, rights, "")
}

func (s *Service) Resolve(ctx context.Context, account, kind string) (Channel, error) {
	rights, err := s.rights(ctx, account)
	if err != nil {
		return Channel{}, err
	}
	channels, err := s.selected(ctx, rights, kind)
	if err != nil {
		return Channel{}, err
	}
	selected, ok := channels[kind]
	if !ok {
		return Channel{}, ErrUnavailable
	}
	return selected, nil
}

func (s *Service) Start(ctx context.Context, account string, c Channel, kind string) (*requestlog.ToolCharge, error) {
	price := c.Price
	if kind == "web_fetch" {
		if !c.FetchEnabled {
			return nil, ErrUnavailable
		}
		price = c.FetchPrice
	}
	return requestlog.New(s.Wallet.DB).WithSettings(s.Settings).StartTool(ctx, s.Wallet, account, kind, c.ID, c.Name, c.Provider, price, c.Revision)
}
