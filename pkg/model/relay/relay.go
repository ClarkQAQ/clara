// Package relay provides model routing and Responses/Completions protocol conversion.
package relay

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"clara/pkg/model/relay/internal/models"
	"clara/pkg/model/relay/internal/models/completions"
	"clara/pkg/model/relay/internal/models/responses"
	"github.com/klauspost/compress/zstd"
)

// Protocol is an upstream wire protocol.
type Protocol string

const (
	ProtocolResponses   Protocol = "responses"
	ProtocolCompletions Protocol = "completions"
)

// Upstream configures one model endpoint.
type Upstream struct {
	BaseURL    string
	APIKey     string
	Protocol   Protocol
	Model      string
	Headers    http.Header
	HTTPClient interface {
		Do(*http.Request) (*http.Response, error)
	}
}

// Config configures a Relay handler.
type Config struct {
	// MaxRequestBodyBytes limits decoded requests. Zero uses the package default.
	MaxRequestBodyBytes int
	// WebSocketLifetime reclaims idle downstream connections between turns. Zero uses one hour.
	WebSocketLifetime time.Duration
	Upstreams         map[string]Upstream
	Default           string
	// StrictModels rejects explicit aliases missing from Upstreams.
	StrictModels bool
	Authorize    func(*http.Request) error
}

// Handler routes Responses and Chat Completions requests.
type Handler struct {
	config Config
	chains *chainStore
}

// New creates a Relay handler.
func New(config Config) (*Handler, error) {
	if config.MaxRequestBodyBytes < 0 {
		return nil, errors.New("relay: negative request size")
	}
	if config.MaxRequestBodyBytes == 0 {
		config.MaxRequestBodyBytes = MaxRequestBodyBytes
	}
	if config.WebSocketLifetime < 0 {
		return nil, errors.New("relay: negative WebSocket lifetime")
	}
	if config.WebSocketLifetime == 0 {
		config.WebSocketLifetime = time.Hour
	}
	if len(config.Upstreams) == 0 {
		return nil, errors.New("relay: at least one upstream is required")
	}
	for name, upstream := range config.Upstreams {
		if upstream.BaseURL == "" {
			return nil, fmt.Errorf("relay: upstream %s has no base URL", name)
		}
		if upstream.Protocol != ProtocolResponses && upstream.Protocol != ProtocolCompletions {
			return nil, fmt.Errorf("relay: upstream %s has invalid protocol %q", name, upstream.Protocol)
		}
	}
	config.Upstreams = maps.Clone(config.Upstreams)
	for name, upstream := range config.Upstreams {
		upstream.Headers = upstream.Headers.Clone()
		config.Upstreams[name] = upstream
	}
	if config.Default == "" {
		config.Default = "default"
		if _, ok := config.Upstreams[config.Default]; !ok {
			config.Default = slices.Sorted(maps.Keys(config.Upstreams))[0]
		}
	}
	if _, ok := config.Upstreams[config.Default]; !ok {
		return nil, fmt.Errorf("unknown default upstream %q", config.Default)
	}
	return &Handler{config: config, chains: newChainStore(512)}, nil
}

// ServeHTTP implements the Relay HTTP surface.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.config.Authorize != nil {
		if err := h.config.Authorize(r); err != nil {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", err.Error())
			return
		}
	}
	switch r.URL.Path {
	case "/healthz", "/v1/healthz":
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok\n")
	case "/v1/responses":
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			h.serveWebSocket(w, r)
			return
		}
		h.handleResponses(w, r, nil)
	case "/v1/responses/compact":
		h.handleResponses(w, r, nil)
	case "/v1/chat/completions":
		h.handleCompletions(w, r)
	default:
		writeJSONError(w, http.StatusNotFound, "not_found", "unknown Relay path")
	}
}

func (h *Handler) model(modelName string) (models.Model, Upstream, error) {
	upstream, ok := h.config.Upstreams[modelName]
	if !ok && (!h.config.StrictModels || modelName == "") {
		upstream, ok = h.config.Upstreams[h.config.Default]
	}
	if !ok {
		return nil, Upstream{}, fmt.Errorf("relay: no upstream for model %q", modelName)
	}
	modelID := upstream.Model
	if modelID == "" {
		modelID = modelName
	}
	switch upstream.Protocol {
	case ProtocolResponses:
		var doer responses.HTTPDoer
		if upstream.HTTPClient != nil {
			doer = upstream.HTTPClient
		}
		adapter, err := responses.New(responses.Config{
			BaseURL: upstream.BaseURL, APIKey: upstream.APIKey, Model: modelID,
			Headers: upstream.Headers, HTTPClient: doer,
		})
		return adapter, upstream, err
	case ProtocolCompletions:
		var doer completions.HTTPDoer
		if upstream.HTTPClient != nil {
			doer = upstream.HTTPClient
		}
		adapter, err := completions.New(completions.Config{
			BaseURL: upstream.BaseURL, APIKey: upstream.APIKey, Model: modelID,
			Headers: upstream.Headers, HTTPClient: doer,
		})
		return adapter, upstream, err
	default:
		return nil, upstream, errors.New("relay: invalid upstream protocol")
	}
}

type chainKey struct {
	owner [32]byte
	model string
	id    string
}

func requestChainKey(r *http.Request, model, id string) chainKey {
	return chainKey{sha256.Sum256([]byte(r.Header.Get("Authorization") + "\x00" + r.Header.Get("X-API-Key"))), model, id}
}

type chainEntry struct {
	items []json.RawMessage
	bytes int
}

type chainStore struct {
	mu      sync.Mutex
	max     int
	entries map[chainKey]chainEntry
	order   []chainKey
	bytes   int
}

func newChainStore(max int) *chainStore {
	return &chainStore{max: max, entries: map[chainKey]chainEntry{}}
}

func (s *chainStore) get(id chainKey) (chainEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[id]
	return entry, ok
}

func (s *chainStore) put(id chainKey, items []json.RawMessage) {
	entry := chainEntry{items: items}
	for _, item := range items {
		entry.bytes += len(item)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.entries[id]; ok {
		s.bytes -= old.bytes
	} else {
		s.order = append(s.order, id)
	}
	s.entries[id] = entry
	s.bytes += entry.bytes
	for len(s.order) > s.max || s.bytes > 64<<20 {
		old := s.order[0]
		s.order = s.order[1:]
		s.bytes -= s.entries[old].bytes
		delete(s.entries, old)
	}
}

// MaxRequestBodyBytes is the decoded size limit for an individual model request.
const MaxRequestBodyBytes = 32 << 20

// ReadRequestBody decodes and closes the incoming JSON body. Converters receive
// uncompressed JSON, so a second pass must not decode the same request again.
func ReadRequestBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return ReadRequestBodyLimit(w, r, MaxRequestBodyBytes)
}

// ReadRequestBodyLimit enforces the caller's decoded model request budget.
func ReadRequestBodyLimit(w http.ResponseWriter, r *http.Request, limit int) ([]byte, error) {
	if limit == 0 {
		limit = MaxRequestBodyBytes
	}
	defer r.Body.Close()
	body := r.Body
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "zstd") {
		decoder, err := zstd.NewReader(body)
		if err != nil {
			return nil, err
		}
		defer decoder.Close()
		body = io.NopCloser(decoder)
		r.Header.Del("Content-Encoding")
	}
	return io.ReadAll(http.MaxBytesReader(w, body, int64(limit)))
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"type": "invalid_request_error", "code": code, "message": message,
		},
	})
}

const previousNotFoundCode = "previous_response_not_found"

func timeNowUnix() int64 { return time.Now().Unix() }
