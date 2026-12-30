package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"clara/pkg/model"
	corerelay "clara/pkg/model/relay"
	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
)

// Match the Pi coding agent and the Bun version used for its release binaries.
const (
	codexOriginator = "pi"
	codexPiVersion  = "1.12.0"
	codexBunVersion = "1.4.4"
)

func codexUserAgent(platform, arch string) string {
	if platform == "windows" {
		platform = "win32"
	}
	switch arch {
	case "amd64":
		arch = "x64"
	case "386":
		arch = "ia32"
	}
	return codexOriginator + "/" + codexPiVersion + " (" + platform + "; bun/" + codexBunVersion + "; " + arch + ")"
}

func newCodexSessionID() string {
	return uuid.Must(uuid.NewV7()).String()
}

type codexSession struct {
	account, alias, session string
	binding                 [32]byte
}

type codexSocket struct {
	conn       *websocket.Conn
	timer      *time.Timer
	config     []byte
	responseID string
	history    continuation
}

// Only idle sockets are visible. A concurrent turn starts with its complete input.
type codexSockets struct {
	mu     sync.Mutex
	idle   map[codexSession]*codexSocket
	closed bool
}

func (p *codexSockets) take(key codexSession) *codexSocket {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry := p.idle[key]
	if entry != nil {
		entry.timer.Stop()
		delete(p.idle, key)
	}
	return entry
}

func (e *codexSocket) close() {
	if e.conn != nil {
		_ = e.conn.CloseNow()
	}
}

func (p *codexSockets) put(key codexSession, entry *codexSocket, idle time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || key.session == "" || p.idle[key] != nil {
		entry.close()
		return
	}
	if p.idle == nil {
		p.idle = make(map[codexSession]*codexSocket)
	}
	p.idle[key] = entry
	var timer *time.Timer
	timer = time.AfterFunc(idle, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.idle[key] == entry && entry.timer == timer {
			delete(p.idle, key)
			entry.close()
		}
	})
	entry.timer = timer
}

func (p *codexSockets) forget(session string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, entry := range p.idle {
		if key.session == session {
			delete(p.idle, key)
			entry.timer.Stop()
			entry.close()
		}
	}
}

func (p *codexSockets) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, entry := range p.idle {
		entry.timer.Stop()
		entry.close()
	}
	clear(p.idle)
}

func codexInput(body map[string]json.RawMessage, session string) error {
	items, ok := inputItems(body["input"])
	if !ok {
		return errors.New("invalid Codex input")
	}
	for i, raw := range items {
		var item map[string]json.RawMessage
		if json.Unmarshal(raw, &item) != nil || item == nil {
			return errors.New("invalid Codex input item")
		}
		if string(item["role"]) == `"system"` {
			item["role"] = json.RawMessage(`"developer"`)
		}
		items[i], _ = json.Marshal(item)
	}
	if items == nil {
		items = []json.RawMessage{}
	}
	body["input"], _ = json.Marshal(items)
	delete(body, "previous_response_id")
	body["store"] = json.RawMessage("false")
	body["stream"] = json.RawMessage("true")
	if session != "" && body["prompt_cache_key"] == nil {
		body["prompt_cache_key"], _ = json.Marshal(session)
	}
	if body["tool_choice"] == nil {
		body["tool_choice"] = json.RawMessage(`"auto"`)
	}
	if body["parallel_tool_calls"] == nil {
		body["parallel_tool_calls"] = json.RawMessage("true")
	}
	var include []string
	if raw := body["include"]; raw != nil && json.Unmarshal(raw, &include) != nil {
		return errors.New("invalid Codex include")
	}
	if !slices.Contains(include, "reasoning.encrypted_content") {
		include = append(include, "reasoning.encrypted_content")
	}
	body["include"], _ = json.Marshal(include)
	var text map[string]json.RawMessage
	if raw := body["text"]; raw != nil && json.Unmarshal(raw, &text) != nil {
		return errors.New("invalid Codex text")
	}
	if text == nil {
		text = make(map[string]json.RawMessage)
	}
	if reasoning := body["reasoning"]; reasoning != nil {
		var options map[string]json.RawMessage
		if json.Unmarshal(reasoning, &options) != nil {
			return errors.New("invalid Codex reasoning")
		}
		if options["effort"] != nil && options["summary"] == nil {
			options["summary"] = json.RawMessage(`"auto"`)
			body["reasoning"], _ = json.Marshal(options)
		}
	}
	if text["verbosity"] == nil {
		text["verbosity"] = json.RawMessage(`"low"`)
	}
	body["text"], _ = json.Marshal(text)
	return nil
}

func (c *attemptClient) doCodex(r *http.Request, input map[string]json.RawMessage) (*http.Response, error) {
	compact := strings.HasSuffix(r.URL.Path, "/compact")
	if !compact {
		if err := codexInput(input, c.dest.session); err != nil {
			return nil, err
		}
	}
	key := codexSession{c.dest.account, c.dest.alias, c.dest.session, c.dest.binding()}
	var rejected string
	for {
		grant, err := c.service.resolveCodex(r.Context(), c.dest.candidate, rejected)
		if err != nil {
			return nil, err
		}
		if grant.AccountID != c.dest.codexAccount {
			return nil, ErrUpstreamUnavailable
		}
		headers := c.dest.upstream.Headers.Clone()
		headers.Set("Authorization", "Bearer "+grant.Access)
		headers.Set("ChatGPT-Account-Id", grant.AccountID)
		if headers.Get("Originator") == "" {
			headers.Set("Originator", codexOriginator)
		}
		if headers.Get("User-Agent") == "" {
			headers.Set("User-Agent", codexUserAgent(runtime.GOOS, runtime.GOARCH))
		}
		if key.session != "" {
			headers.Set("Session-Id", key.session)
			headers.Set("X-Client-Request-Id", key.session)
		}
		var response *http.Response
		// Keep the foreground socket's continuation intact while predicting
		// with the same cache key and full input on a separate HTTP request.
		if !compact && !model.IsSuggestion(r.Context()) {
			response, err = c.codexWebSocket(r, headers.Clone(), input, key)
			if err != nil {
				return nil, err
			}
		}
		if response == nil {
			response, err = c.codexHTTP(r, headers, input, compact)
		}
		if err != nil || response.StatusCode != http.StatusUnauthorized || rejected != "" {
			return response, err
		}
		response.Body.Close()
		rejected = grant.Access
	}
}

func (c *attemptClient) codexHTTP(r *http.Request, headers http.Header, body map[string]json.RawMessage, compact bool) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if err := c.checkSize(raw); err != nil {
		return nil, err
	}
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	headers.Set("OpenAI-Beta", "responses=experimental")
	headers.Del("Content-Encoding")
	if !compact {
		headers.Set("Accept", "text/event-stream")
		if enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest)); err == nil {
			raw = enc.EncodeAll(raw, nil)
			enc.Close()
			headers.Set("Content-Encoding", "zstd")
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, r.URL.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header, req.Host = headers, r.Host
	return c.client.Do(c.watch.Request(req))
}

func (e *codexSocket) create(body map[string]json.RawMessage) ([]byte, bool) {
	fields := clonePayload(body)
	delete(fields, "input")
	delete(fields, "max_output_tokens")
	config, _ := json.Marshal(fields)
	frame := clonePayload(body)
	frame["type"] = json.RawMessage(`"response.create"`)
	incremental := false
	if e.responseID != "" && e.history.replayable && bytes.Equal(config, e.config) {
		items, _ := inputItems(body["input"])
		n := len(e.history.items)
		if len(items) >= n && slices.EqualFunc(items[:n], e.history.items, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
			frame["input"], _ = json.Marshal(items[n:])
			frame["previous_response_id"], _ = json.Marshal(e.responseID)
			incremental = true
		}
	}
	e.config = config
	e.responseID, e.history = "", continuation{}
	raw, _ := json.Marshal(frame)
	return raw, incremental
}

// A nil response without an error requests SSE before the first WebSocket event.
func (c *attemptClient) codexWebSocket(r *http.Request, headers http.Header, input map[string]json.RawMessage, key codexSession) (*http.Response, error) {
	ctx := r.Context()
	pool := &c.service.sockets
	entry := pool.take(key)
	fallback := func() (*http.Response, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pool.put(key, &codexSocket{}, c.service.Auth.Settings.Limits().ResponsesSocketTimeout)
		return nil, nil
	}
	if entry != nil && entry.conn == nil {
		return fallback()
	}
	headers.Del("Accept")
	headers.Del("Content-Type")
	headers.Del("Content-Encoding")
	headers.Set("OpenAI-Beta", "responses_websockets=2026-02-06")
	if key.session == "" {
		requestID := newCodexSessionID()
		headers.Set("Session-Id", requestID)
		headers.Set("X-Client-Request-Id", requestID)
	}
	for retry := false; ; retry = true {
		if entry == nil {
			conn, res, err := websocket.Dial(c.watch.HTTPContext(), r.URL.String(), &websocket.DialOptions{HTTPClient: c.client, HTTPHeader: headers})
			if err != nil {
				if res != nil && res.StatusCode >= 400 && !slices.Contains([]int{404, 405, 426, 501, 502, 503, 504}, res.StatusCode) {
					return res, nil
				}
				return fallback()
			}
			conn.SetReadLimit(-1)
			entry = &codexSocket{conn: conn}
		}
		frame, delta := entry.create(input)
		if err := c.checkSize(frame); err != nil {
			entry.close()
			return nil, err
		}
		err := c.writeCodexFrame(ctx, entry.conn, frame)
		var raw []byte
		if err == nil {
			c.watch.Sent()
			_, raw, err = entry.conn.Read(ctx)
		}
		if err != nil {
			entry.close()
			if websocket.CloseStatus(err) == websocket.StatusPolicyViolation {
				return nil, err
			}
			return fallback()
		}
		var event struct {
			Type, Code string
			Status     int
			Error      struct{ Code string }
		}
		_ = json.Unmarshal(raw, &event)
		if event.Type == "error" {
			if event.Code == "" {
				event.Code = event.Error.Code
			}
			if !retry && (event.Code == "websocket_connection_limit_reached" || delta && event.Code == "previous_response_not_found") {
				entry.close()
				entry = nil
				continue
			}
			if event.Status >= 400 && event.Status <= 599 {
				entry.close()
				return &http.Response{StatusCode: event.Status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			}
		}
		c.started = true
		reader := &codexStream{service: c.service, ctx: ctx, entry: entry, pool: pool, key: key, input: input}
		reader.push(raw)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: reader}, nil
	}
}

func (c *attemptClient) writeCodexFrame(ctx context.Context, conn *websocket.Conn, frame []byte) error {
	w, err := conn.Writer(ctx, websocket.MessageText)
	if err != nil {
		return err
	}
	for len(frame) > 0 {
		n, err := w.Write(frame[:min(len(frame), 32<<10)])
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		frame = frame[n:]
		c.watch.Uploaded()
	}
	return w.Close()
}

type codexStream struct {
	service *Service
	ctx     context.Context
	entry   *codexSocket
	pool    *codexSockets
	key     codexSession
	input   map[string]json.RawMessage
	events  corerelay.ResponseEvents
	pending bytes.Buffer
	done    bool
}

func (s *codexStream) push(raw []byte) {
	if emptyModelEvent(raw) {
		return
	}
	var frame map[string]json.RawMessage
	if json.Unmarshal(raw, &frame) != nil || s.events.Observe(frame) != nil {
		s.done = true
	} else {
		switch string(frame["type"]) {
		case `"response.completed"`:
			s.done = true
			var response struct {
				ID     string
				Output json.RawMessage
			}
			if json.Unmarshal(frame["response"], &response) == nil {
				s.entry.responseID = response.ID
				s.entry.history = makeContinuation(s.input, continuation{}, s.key.binding, false, response.Output)
			}
		case `"response.incomplete"`, `"response.failed"`, `"error"`:
			s.done = true
		}
		raw, _ = json.Marshal(frame)
	}
	s.pending.WriteString("data: ")
	s.pending.Write(raw)
	s.pending.WriteString("\n\n")
}

func (s *codexStream) Read(p []byte) (int, error) {
	for s.pending.Len() == 0 && !s.done {
		_, raw, err := s.entry.conn.Read(s.ctx)
		if err != nil {
			return 0, err
		}
		s.push(raw)
	}
	return s.pending.Read(p)
}

func (s *codexStream) Close() error {
	if s.done && s.entry.responseID != "" && s.pending.Len() == 0 {
		s.pool.put(s.key, s.entry, s.service.Auth.Settings.Limits().ResponsesSocketTimeout)
	} else {
		s.entry.close()
	}
	return nil
}
