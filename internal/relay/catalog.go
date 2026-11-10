package relay

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/db"
	"clara-code/pkg/util/id"
	"golang.org/x/net/http/httpguts"
)

var (
	ErrRoute               = errors.New("模型路由配置无效")
	ErrModel               = errors.New("模型或推理强度不可用，请重新选择")
	ErrReferenced          = errors.New("渠道、上游模型或密钥仍被模型路由引用")
	ErrUpstreamUnavailable = errors.New("该上游或密钥目前不可用")
	ErrRevision            = errors.New("模型配置已更新，请刷新后重试")
)

type Key struct {
	ID, Name           string
	Enabled, HasSecret bool
	Secret             *string `json:"-"`
}

type Header struct {
	Name  string
	Value *string `json:"-"`
}

type Channel struct {
	ID, Name, Endpoint     string
	Protocols, Models      []string
	Enabled, HasParameters bool
	Keys                   []Key
	Headers                []Header
	Parameters             *string `json:"-"`
}

type credentials struct {
	Keys       map[string]string
	Headers    map[string]string
	Parameters map[string]json.RawMessage
}

type Candidate struct {
	ChannelID string `json:"channel_id"`
	Model     string `json:"upstream_model"`
	KeyID     string `json:"key_id,omitempty"`
}

type Price struct {
	Currency  string `json:"currency,omitempty"`
	Input     string `json:"input"`
	CacheRead string `json:"cache_read,omitempty"`
	Output    string `json:"output"`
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
	ID, DisplayName             string
	APIEnabled, InternalEnabled bool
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
	priceNumber  = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,8})?$`)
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

func (s *Service) Channels(ctx context.Context) ([]Channel, error) {
	return listConfig(ctx, s.DB, "SELECT config FROM model_channels ORDER BY id", func(row scanner) (Channel, error) {
		var item Channel
		var raw string
		if err := row.Scan(&raw); err != nil {
			return item, err
		}
		err := json.Unmarshal([]byte(raw), &item)
		return item, err
	})
}

type scanner interface{ Scan(...any) error }
type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func listConfig[T any](ctx context.Context, q queryer, statement string, decode func(scanner) (T, error), args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []T
	for rows.Next() {
		value, err := decode(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, value)
	}
	return list, rows.Err()
}

func (s *Service) channel(ctx context.Context, q queryer, key string) (Channel, credentials, error) {
	var value Channel
	secret := credentials{Keys: map[string]string{}, Headers: map[string]string{}}
	var raw string
	var encrypted []byte
	if err := q.QueryRowContext(ctx, "SELECT config,credentials FROM model_channels WHERE id=?", key).Scan(&raw, &encrypted); err != nil {
		return value, secret, err
	}
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return value, secret, err
	}
	if len(encrypted) > 0 {
		raw, err := s.key.OpenText("model-channel:"+key, encrypted)
		if err != nil {
			return value, secret, err
		}
		if err := json.Unmarshal([]byte(raw), &secret); err != nil {
			return value, secret, err
		}
	}
	return value, secret, nil
}

func (s *Service) PutChannel(ctx context.Context, actor audit.Actor, value Channel) (Channel, error) {
	value.Name = strings.TrimSpace(value.Name)
	if _, err := endpoint(value.Endpoint); err != nil {
		return Channel{}, err
	}
	if value.Name == "" || len(value.Name) > 120 || len(value.Models) == 0 || len(value.Models) > 500 || len(value.Keys) > 50 || len(value.Headers) > 50 || len(value.Protocols) == 0 {
		return Channel{}, ErrRoute
	}
	for _, p := range value.Protocols {
		if p != "responses" && p != "completions" {
			return Channel{}, ErrRoute
		}
	}
	value.Protocols = unique(value.Protocols)
	value.Models = unique(value.Models)
	for _, m := range value.Models {
		if strings.TrimSpace(m) != m || m == "" || len(m) > 255 {
			return Channel{}, ErrRoute
		}
	}
	if value.ID == "" {
		value.ID = id.New("model-channel")
	}
	err := s.DB.Atomic(ctx, []db.Module{db.Accounts, db.Audit}, func(tx *sql.Tx) error {
		old, previous, err := s.channel(ctx, tx, value.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var before any
		if err == nil {
			before = old
			if err := checkReferences(ctx, tx, value.ID, value.Models, value.Keys); err != nil {
				return err
			}
		}
		next, err := channelCredentials(&value, previous)
		if err != nil {
			return err
		}

		if value.Parameters != nil {
			raw := strings.TrimSpace(*value.Parameters)
			next.Parameters = nil
			if raw != "" && (len(raw) > 65536 || json.Unmarshal([]byte(raw), &next.Parameters) != nil || next.Parameters == nil) {
				return ErrRoute
			}
		}
		for name := range next.Parameters {
			if protectedParameter(name) {
				return fmt.Errorf("%w: %s 由网关控制", ErrRoute, name)
			}
		}
		value.Parameters = nil
		value.HasParameters = len(next.Parameters) > 0
		var encrypted []byte
		if len(next.Keys)+len(next.Headers)+len(next.Parameters) > 0 {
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_channels VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET config=excluded.config,credentials=excluded.credentials`, value.ID, string(raw), encrypted); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "model_channel.put", value.ID, before, value, map[string]bool{
			"keys_changed": !equalJSON(previous.Keys, next.Keys), "headers_changed": !equalJSON(previous.Headers, next.Headers),
			"parameters_changed": !equalJSON(previous.Parameters, next.Parameters),
		})
	})
	return value, err
}

func channelCredentials(value *Channel, previous credentials) (credentials, error) {
	if len(value.Keys) > 50 || len(value.Headers) > 50 {
		return credentials{}, ErrRoute
	}
	next := credentials{Keys: map[string]string{}, Headers: map[string]string{}, Parameters: previous.Parameters}
	for i := range value.Keys {
		entry := &value.Keys[i]
		if entry.ID == "" {
			entry.ID = id.New("model-key")
		}
		if len(entry.ID) > 120 || len(entry.Name) > 120 || strings.TrimSpace(entry.Name) == "" {
			return credentials{}, ErrRoute
		}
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

func checkReferences(ctx context.Context, q queryer, id string, models []string, keys []Key) error {
	rows, err := q.QueryContext(ctx, "SELECT config FROM managed_models")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var model Model
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &model); err != nil {
			return err
		}
		for _, candidate := range model.Candidates {
			if candidate.ChannelID == id && (!slices.Contains(models, candidate.Model) || (candidate.KeyID != "" && !hasKey(keys, candidate.KeyID))) {
				return ErrReferenced
			}
		}
	}
	return rows.Err()
}

func hasKey(keys []Key, id string) bool {
	return slices.ContainsFunc(keys, func(key Key) bool { return key.ID == id })
}

func channelConfig(ctx context.Context, q queryer, id string) (Channel, error) {
	var value Channel
	var raw string
	if err := q.QueryRowContext(ctx, "SELECT config FROM model_channels WHERE id=?", id).Scan(&raw); err != nil {
		return value, err
	}
	err := json.Unmarshal([]byte(raw), &value)
	return value, err
}

func (s *Service) RevealChannelValue(ctx context.Context, actor audit.Actor, channelID, keyID, header string) (string, error) {
	if (keyID == "") == (header == "") {
		return "", ErrRoute
	}
	var value string
	err := s.DB.Atomic(ctx, []db.Module{db.Accounts, db.Audit}, func(tx *sql.Tx) error {
		_, secrets, err := s.channel(ctx, tx, channelID)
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
			return sql.ErrNoRows
		}
		return audit.Record(ctx, tx, actor, "model_channel.value.reveal", channelID, nil, nil, details)
	})
	if err != nil {
		return "", err
	}
	return value, nil
}

func (s *Service) DeleteChannel(ctx context.Context, actor audit.Actor, id string) error {
	return s.DB.Atomic(ctx, []db.Module{db.Accounts, db.Audit}, func(tx *sql.Tx) error {
		var value Channel
		var raw string
		if err := tx.QueryRowContext(ctx, "SELECT config FROM model_channels WHERE id=?", id).Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return err
		}
		if err := checkReferences(ctx, tx, id, nil, nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM model_channels WHERE id=?", id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "model_channel.delete", id, value, nil, nil)
	})
}

const modelFields = "config,active,revision,price_version"

func scanModel(row scanner) (Model, error) {
	var value Model
	var raw string
	if err := row.Scan(&raw, &value.Active, &value.Revision, &value.PriceVersion); err != nil {
		return value, err
	}
	err := json.Unmarshal([]byte(raw), &value)
	return value, err
}

func (s *Service) Managed(ctx context.Context) ([]Model, error) {
	return listConfig(ctx, s.DB, "SELECT "+modelFields+" FROM managed_models ORDER BY id", scanModel)
}

func (s *Service) PutModel(ctx context.Context, actor audit.Actor, value Model) (Model, error) {
	value.DisplayName = strings.TrimSpace(value.DisplayName)
	if !modelID.MatchString(value.ID) || len(value.DisplayName) > 120 || value.ContextWindow < 0 || value.MaxOutput < 0 ||
		(value.ContextWindow > 0 && value.MaxOutput >= value.ContextWindow) || len(value.Candidates) > 32 || value.Active < 0 ||
		(len(value.Candidates) > 0 && value.Active >= len(value.Candidates)) ||
		(len(value.Candidates) == 0 && (value.Active != 0 || value.APIEnabled || value.InternalEnabled)) {
		return Model{}, ErrRoute
	}
	for _, modality := range value.Modalities {
		if !slices.Contains([]string{"text", "image", "audio", "file", "video"}, modality) {
			return Model{}, ErrRoute
		}
	}
	value.Modalities = unique(value.Modalities)
	if len(value.Modalities) == 0 {
		value.Modalities = []string{"text", "image"}
	}
	if err := normalizeEfforts(&value); err != nil {
		return Model{}, err
	}
	if price := value.Price; price != nil {
		price.Currency = s.Config.BillingCurrency
		if !priceNumber.MatchString(price.Input) || !priceNumber.MatchString(price.Output) ||
			(price.CacheRead != "" && !priceNumber.MatchString(price.CacheRead)) {
			return Model{}, ErrRoute
		}
	}
	err := s.DB.Atomic(ctx, []db.Module{db.Accounts, db.Audit}, func(tx *sql.Tx) error {
		old, err := scanModel(tx.QueryRowContext(ctx, "SELECT "+modelFields+" FROM managed_models WHERE id=?", value.ID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var before any
		if err == nil {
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
			channel, err := channelConfig(ctx, tx, candidate.ChannelID)
			if err != nil {
				return err
			}
			if !slices.Contains(channel.Models, candidate.Model) || (candidate.KeyID != "" && !hasKey(channel.Keys, candidate.KeyID)) {
				return ErrRoute
			}
			if index == value.Active {
				if candidate.KeyID != "" {
					value.ActiveKeyID = candidate.KeyID
				}
				if !hasKey(channel.Keys, value.ActiveKeyID) {
					value.ActiveKeyID = ""
				}
			}
		}
		if len(value.Candidates) == 0 {
			value.ActiveKeyID = ""
		}

		value.PriceVersion = old.PriceVersion
		if !equalJSON(old.Price, value.Price) {
			value.PriceVersion = 0
			if value.Price != nil {
				raw, err := json.Marshal(value.Price)
				if err != nil {
					return err
				}
				if err := tx.QueryRowContext(ctx, "INSERT INTO model_prices(model_id,price) VALUES(?,?) RETURNING version", value.ID, string(raw)).Scan(&value.PriceVersion); err != nil {
					return err
				}
			}
		}
		value.Revision++
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO managed_models(id,config,active,revision,price_version) VALUES(?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET config=excluded.config,active=excluded.active,revision=excluded.revision,price_version=excluded.price_version`,
			value.ID, string(raw), value.Active, value.Revision, value.PriceVersion); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "model.put", value.ID, before, modelAudit(value), nil)
	})
	return value, err
}

func modelAudit(value Model) any {
	return struct {
		Model
		Active       int
		PriceVersion int64
	}{value, value.Active, value.PriceVersion}
}

func (s *Service) DeleteModel(ctx context.Context, actor audit.Actor, id string) error {
	return s.DB.Atomic(ctx, []db.Module{db.Accounts, db.Audit}, func(tx *sql.Tx) error {
		old, err := scanModel(tx.QueryRowContext(ctx, "SELECT "+modelFields+" FROM managed_models WHERE id=?", id))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM managed_models WHERE id=?", id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "model.delete", id, modelAudit(old), nil, nil)
	})
}
