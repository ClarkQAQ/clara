package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/config"
	"clara/internal/secret"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/model/provider"
	"clara/pkg/util/cache"
	"clara/pkg/util/httputil"
	"github.com/coder/websocket"
)

type Service struct {
	requestSpeeds sync.Map
	discoveries   atomic.Pointer[cache.Cache[string, discoveredCatalog]]
	routing       routingCache
	DB            *store.Store
	Auth          auth.Service
	Config        config.Env
	Log           *slog.Logger
	ModelDemo     bool // Set before serving to limit the Agent catalog to the demo model.
	key           *secret.Box
	logs          requestlog.Store
	chains        continuationStore
	codex         codexState
	sockets       codexSockets
}

func New(database *store.Store, authentication auth.Service, cfg config.Env, logger *slog.Logger) (*Service, error) {
	cfg.BillingCurrency = strings.ToUpper(strings.TrimSpace(cfg.BillingCurrency))
	if cfg.BillingCurrency != "" && !currencyCode.MatchString(cfg.BillingCurrency) {
		return nil, errors.New("BILLING_CURRENCY must be a three-letter currency code")
	}
	key, err := secret.New(cfg.SecretsConfigKey)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		DB: database, Auth: authentication, Config: cfg, Log: logger, key: key,
		logs:   requestlog.New(database),
		chains: continuationStore{entries: map[chainKey]continuation{}}, routing: newRoutingCache(),
	}, nil
}

func modelClient() *http.Client {
	client := httputil.Client(0)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}

func (m Model) enabledFor(internal bool) bool {
	if internal {
		return m.InternalEnabled
	}
	return m.APIEnabled
}

func (m Model) allowedByTier(hasTier bool, modelIDs []string) bool {
	if !hasTier {
		return !m.SubscriptionOnly
	}
	return len(modelIDs) == 0 || slices.Contains(modelIDs, m.ID)
}

func DemoModel() Model {
	return Model{ID: "demo", DisplayName: "demo", Efforts: []string{"low", "medium", "high"}, Modalities: []string{"text", "image"}}
}

func (s *Service) visible(ctx context.Context, client *ent.Client, audience catalogAudience) ([]Model, error) {
	internal := audience == catalogAgent
	if internal && s.ModelDemo {
		return []Model{DemoModel()}, nil
	}
	if client == nil {
		client = s.DB.Client
	}
	list, err := managedModels(ctx, client)
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(m Model) bool {
		return !m.enabledFor(internal)
	})
	return list, nil
}

func (s *Service) accountModels(ctx context.Context, tx *ent.Tx, account string, audience catalogAudience) ([]Model, error) {
	var values []Model
	var err error
	if tx != nil {
		values, err = s.visible(ctx, tx.Client(), audience)
	} else {
		values, err = s.cachedModels(ctx, audience)
	}
	if err != nil || len(values) == 0 || (audience == catalogAgent && s.ModelDemo) {
		return values, err
	}
	client := s.DB.Client
	if tx != nil {
		client = tx.Client()
	}
	tier, hasTier, err := billing.ResolveEffectiveTier(ctx, client, account, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(values), func(m Model) bool {
		return !m.allowedByTier(hasTier, tier.Rights.ModelIDs)
	}), nil
}

func (s *Service) Models(ctx context.Context, account string) ([]Model, string, error) {
	values, err := s.accountModels(ctx, nil, account, catalogAgent)
	if err != nil {
		return nil, "", err
	}
	return cloneCatalogModels(values), defaultModel(values), nil
}

func defaultModel(values []Model) string {
	if len(values) > 0 {
		return values[0].ID
	}
	return ""
}

func (s *Service) SelectModel(ctx context.Context, tx *ent.Tx, account, alias, effort string) (string, error) {
	values, err := s.accountModels(ctx, tx, account, catalogAgent)
	if err != nil {
		return "", err
	}
	if alias == "" {
		alias = defaultModel(values)
	}
	for _, value := range values {
		if value.ID == alias && value.supportsEffort(effort) {
			return alias, nil
		}
	}
	return "", ErrModel
}

func (m Model) ReplayReasoning() bool {
	return model.RequiresReasoningReplay(m.ID) || slices.ContainsFunc(m.Candidates, func(c Candidate) bool {
		return model.RequiresReasoningReplay(c.Model)
	})
}

func (s *Service) AgentModel(ctx context.Context, account, alias, _ string) (model.LanguageModel, error) {
	alias, err := s.SelectModel(ctx, nil, account, alias, "")
	if err != nil {
		return nil, err
	}
	value, err := s.model(ctx, account, alias, true)
	if err != nil {
		return nil, err
	}
	options := []provider.Option{
		provider.WithBaseURL("http://clara-gateway.internal/v1"),
		provider.WithAPI(provider.APIResponses),
		provider.WithCodeModeSource(slices.ContainsFunc(value.Candidates, func(c Candidate) bool {
			return model.SupportsCodeModeSource(c.Model, "")
		})),
		provider.WithHTTPClient(&http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.execute(w, r, account, true, nil)
		})}}),
	}
	if len(value.Efforts) > 0 {
		options = append(options, provider.WithReasoningModels(alias))
	}
	client, err := provider.New(options...)
	if err != nil {
		return nil, err
	}
	language, err := client.LanguageModel(ctx, alias)
	if err != nil {
		return nil, err
	}
	return &agentModel{
		LanguageModel: language, settings: s.Auth.Settings, window: value.ContextWindow, maxOutput: value.MaxOutput,
		allRequestsPrompt: value.AllRequestsPrompt, agentPrompt: value.AgentPrompt,
		replayReasoning: value.ReplayReasoning(),
		modalities:      slices.Clone(value.Modalities), efforts: value.Efforts, limits: value.Limits,
	}, nil
}

type agentModel struct {
	model.LanguageModel
	settings          *runtimesettings.Store
	allRequestsPrompt string
	agentPrompt       string
	replayReasoning   bool
	window, maxOutput int64
	modalities        []string
	efforts           []string
	limits            runtimesettings.ModelLimits
}

func (m *agentModel) ReasoningLevels() []string { return slices.Clone(m.efforts) }

func (m *agentModel) ModelPrompts() (string, string) {
	return m.allRequestsPrompt, m.agentPrompt
}

func (m *agentModel) ModelLimits() (int64, int64, []string) {
	return m.window, m.maxOutput, m.modalities
}

func (m *agentModel) ModelRequestBytes() int { return m.settings.Limits().ModelRequestBytes }

func (m *agentModel) ImageLimits() runtimesettings.ModelLimits { return m.limits }

func (m *agentModel) Project(messages []model.Message) []model.Message {
	return m.project(messages, m.replayReasoning)
}

func (m *agentModel) project(messages []model.Message, replay bool) []model.Message {
	projected := model.ProjectResponses(model.ProjectScriptResumes(messages), replay)
	for i, message := range projected {
		parts := make([]model.MessagePart, 0, len(message.Content))
		for _, part := range message.Content {
			if file, ok := model.AsMessagePart[model.FilePart](part); ok {
				modality, _, _ := strings.Cut(file.MediaType, "/")
				switch modality {
				case "image", "audio", "video":
				default:
					modality = "file"
				}
				if !slices.Contains(m.modalities, modality) {
					parts = append(parts, model.TextPart{Text: "[The attachment is incompatible with the selected model]"})
					continue
				}
			}
			parts = append(parts, part)
		}
		projected[i].Content = parts
	}
	return projected
}

func (m *agentModel) prepare(call model.Call) model.Call {
	call.ProviderOptions.ReplayReasoning = m.replayReasoning || call.ProviderOptions.ReplayReasoning
	call.Prompt = m.project(call.Prompt, call.ProviderOptions.ReplayReasoning)
	if effort := call.ProviderOptions.ReasoningEffort; effort != nil && !slices.Contains(m.efforts, string(*effort)) {
		call.ProviderOptions.ReasoningEffort = nil
	}
	return call
}

func (m *agentModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	ctx, capture := captureFailure(ctx)
	response, err := m.LanguageModel.Generate(ctx, m.prepare(call))
	return response, capture.wrap(err)
}

func (m *agentModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	ctx, capture := captureFailure(ctx)
	stream, err := m.LanguageModel.Stream(ctx, m.prepare(call))
	if err != nil || stream == nil {
		return stream, capture.wrap(err)
	}
	return func(yield func(model.StreamPart) bool) {
		for part := range stream {
			if part.Type == model.StreamPartTypeError {
				part.Error = capture.wrap(part.Error)
			}
			if !yield(part) {
				return
			}
		}
	}, nil
}

func (s *Service) model(ctx context.Context, account, id string, internal bool) (Model, error) {
	value, err := s.cachedModel(ctx, id)
	if err != nil {
		return value, err
	}
	if !value.enabledFor(internal) {
		return value, ErrModel
	}
	tier, hasTier, err := billing.ResolveEffectiveTier(ctx, s.DB.Client, account, time.Now().UnixMilli())
	if err != nil {
		return Model{}, err
	}
	if !value.allowedByTier(hasTier, tier.Rights.ModelIDs) {
		return Model{}, ErrModel
	}
	return value, nil
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v1/responses", "/v1/responses/compact", "/v1/chat/completions", "/v1/models", "/v1/healthz":
	default:
		http.NotFound(w, r)
		return
	}
	header := r.Header.Get("Authorization")
	if header == "" {
		header = "Bearer " + r.Header.Get("X-Api-Key")
	}
	account, err := s.Auth.AuthenticateKey(r.Context(), header)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "A model access key is required")
		return
	}
	switch r.URL.Path {
	case "/v1/healthz":
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("ok\n"))
			return
		}
	case "/v1/models":
		if r.Method == http.MethodGet {
			s.models(w, r, account)
			return
		}
	case "/v1/responses":
		if r.Method == http.MethodGet && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			s.socket(w, r, account, header)
			return
		}
		fallthrough
	default:
		if r.Method == http.MethodPost {
			s.execute(w, r, account, false, nil)
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Service) models(w http.ResponseWriter, r *http.Request, account string) {
	list, err := s.accountModels(r.Context(), nil, account, catalogAPI)
	if err != nil {
		writeError(w, 500, "catalog_error", "Could not read the model catalog")
		return
	}
	values := make([]map[string]any, 0, len(list))
	for _, value := range list {
		values = append(values, map[string]any{"id": value.ID, "object": "model", "owned_by": "clara", "display_name": value.DisplayName,
			"context_window": value.ContextWindow, "max_output_tokens": value.MaxOutput, "input_modalities": value.Modalities})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": values})
}

func (s *Service) socket(w http.ResponseWriter, r *http.Request, account, header string) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	// Read the current limit after receiving each frame header. A reused
	// connection must not retain the limit from its handshake.
	conn.SetReadLimit(-1)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	frames := make(chan []byte, 1)
	go func() {
		defer cancel()
		for {
			_, reader, err := conn.Reader(ctx)
			if err != nil {
				return
			}
			limit := s.Auth.Settings.Limits().ModelRequestBytes
			raw, err := io.ReadAll(http.MaxBytesReader(nil, io.NopCloser(reader), int64(limit)))
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				_ = sendSocketError(ctx, conn, http.StatusRequestEntityTooLarge, "request_too_large", fmt.Sprintf("The model request exceeds %d bytes", limit))
				return
			}
			if err != nil {
				return
			}
			select {
			case frames <- raw:
			case <-ctx.Done():
				return
			}
		}
	}()
	local := &continuationStore{session: newCodexSessionID(), entries: map[chainKey]continuation{}}
	defer s.sockets.forget(local.session)
	for {
		var raw []byte
		select {
		case raw = <-frames:
		case <-time.After(s.Auth.Settings.Limits().ResponsesSocketTimeout):
			_ = sendSocketError(ctx, conn, 400, "websocket_connection_limit_reached", "Reconnect to continue this session")
			return
		case <-ctx.Done():
			return
		}
		if identity, err := s.Auth.AuthenticateKey(ctx, header); err != nil || identity != account {
			_ = conn.Close(websocket.StatusPolicyViolation, "API key expired")
			return
		}
		payload := map[string]json.RawMessage{}
		var kind string
		if json.Unmarshal(raw, &payload) != nil || json.Unmarshal(payload["type"], &kind) != nil || kind != "response.create" {
			_ = sendSocketError(ctx, conn, 400, "invalid_request", "A response.create message is required")
			continue
		}
		if v := string(payload["generate"]); v != "" && v != "true" && v != "false" {
			_ = sendSocketError(ctx, conn, 400, "invalid_request", "generate must be a boolean")
			continue
		}
		if string(payload["background"]) == "true" || payload["stream_options"] != nil {
			_ = sendSocketError(ctx, conn, 400, "invalid_request", "background and stream_options are unavailable over WebSocket")
			continue
		}
		warm := string(payload["generate"]) == "false"
		delete(payload, "generate")
		delete(payload, "background")
		delete(payload, "type")
		if payload["store"] == nil {
			payload["store"] = json.RawMessage("false")
		}
		payload["stream"] = json.RawMessage("true")
		body, err := json.Marshal(payload)
		if err != nil {
			return
		}
		request := newRequest(r.WithContext(ctx), body)
		request.Method = http.MethodPost
		request.Header.Del("Upgrade")
		out := newSocketWriter(ctx, conn)
		out.input, out.warm = raw, warm
		s.execute(out, request, account, false, local)
		if out.err != nil {
			return
		}
	}
}
