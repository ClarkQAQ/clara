package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"clara/internal/requestlog"
	"clara/pkg/model"
	corerelay "clara/pkg/model/relay"
	"github.com/coder/websocket"
)

type attemptWriter struct {
	target                                   http.ResponseWriter
	header                                   http.Header
	alias                                    string
	status                                   int
	pending                                  bytes.Buffer
	buffer                                   bytes.Buffer
	committed, failed, retryStream, terminal bool
	writeErr                                 error
	responseID, previousID                   string
	chat, invalid                            bool
	choices                                  int
	finishes                                 map[int]bool
	events                                   corerelay.ResponseEvents
	output                                   json.RawMessage
	usage                                    *requestlog.Usage
	hideBillingUsage                         bool
	chunk                                    func()
	reportError                              func(int, string, string)
	requestFailure                           *failureRequest
	desktop                                  bool
	reasoning                                *responseReasoning
	privateResponseTools                     []string
	privateResponse                          bool
	logLimit                                 int
	logCompletion                            *chatLogCompletion
	logResult                                requestlog.Body
}

func newAttemptWriter(w http.ResponseWriter, alias string) *attemptWriter {
	return &attemptWriter{target: w, header: make(http.Header), alias: alias}
}

func (w *attemptWriter) Header() http.Header { return w.header }
func (w *attemptWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *attemptWriter) Flush() {}
func (w *attemptWriter) stream() bool {
	return strings.Contains(w.header.Get("Content-Type"), "text/event-stream")
}
func (w *attemptWriter) streamBroken() bool {
	return w.stream() && !w.terminal && !w.failed && w.status < 400
}

func (w *attemptWriter) readStream(r io.Reader) error {
	buffer := make([]byte, 32<<10)
	for !w.terminal && !w.failed && !w.invalid {
		n, err := r.Read(buffer)
		if n != 0 {
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return writeErr
			}
		}
		if err != nil {
			if err == io.EOF || w.terminal {
				return nil
			}
			return err
		}
	}
	return nil
}

func (w *attemptWriter) Write(p []byte) (int, error) {
	w.WriteHeader(200)
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if w.buffer.Len()+len(p) > 32<<20 {
		w.failed, w.retryStream = true, true
		return 0, errors.New("model response exceeds the relay buffer")
	}
	_, _ = w.buffer.Write(p)
	if w.stream() {
		for {
			raw := nextEvent(&w.buffer)
			if raw == nil {
				break
			}
			w.event(raw)
			if w.writeErr != nil {
				return 0, w.writeErr
			}
		}
	}
	return len(p), nil
}

func (w *attemptWriter) finish() {
	if w.stream() {
		if w.buffer.Len() > 0 {
			w.event(w.buffer.Bytes())
			w.buffer.Reset()
		}
		return
	}
	if w.buffer.Len() == 0 {
		return
	}
	data := w.buffer.Bytes()
	if w.status < 400 {
		var frame map[string]json.RawMessage
		if json.Unmarshal(data, &frame) == nil && frame != nil {
			_, frame = w.observe(frame)
			data, _ = json.Marshal(frame)
		}
	}
	_, _ = w.pending.Write(data)
	w.buffer.Reset()
}

func (w *attemptWriter) chatFinished() bool {
	if len(w.finishes) != max(w.choices, 1) {
		return false
	}
	for i := range len(w.finishes) {
		if !w.finishes[i] {
			return false
		}
	}
	return true
}

func (w *attemptWriter) event(raw []byte) {
	if w.terminal || w.failed || w.invalid {
		return
	}
	data, hasData := eventData(raw)
	if !hasData {
		if w.committed {
			w.emit(raw)
		}
		return
	}
	if bytes.Equal(data, []byte("[DONE]")) {
		if w.chat && w.chatFinished() {
			w.terminal = true
			w.push(raw, true)
		} else {
			w.invalid = true
		}
		return
	}
	var frame map[string]json.RawMessage
	if json.Unmarshal(data, &frame) != nil || frame == nil || !w.validateEvent(frame) {
		w.invalid = true
		return
	}
	emit, frame := w.observe(frame)
	if w.failed && w.committed && w.publicRejection().Code != "" {
		w.emitFailure()
		return
	}
	if w.hideBillingUsage && len(frame["usage"]) != 0 {
		var choices []json.RawMessage
		if parseUsage(frame["usage"]) != nil && json.Unmarshal(frame["choices"], &choices) == nil && len(choices) == 0 {
			return
		}
		delete(frame, "usage")
	}
	if w.logCompletion != nil && !w.terminal && !w.failed {
		w.logCompletion.observe(frame)
	}
	data, _ = json.Marshal(frame)
	var kind string
	_ = json.Unmarshal(frame["type"], &kind)
	var rendered []byte
	if kind != "" {
		rendered = fmt.Appendf(rendered, "event: %s\n", kind)
	}
	rendered = fmt.Appendf(rendered, "data: %s\n\n", data)
	w.push(rendered, emit)
	if w.reasoning != nil && w.committed && emit && w.writeErr == nil && !w.failed {
		w.reasoning.observe(kind, frame)
	}
	if w.chunk != nil && w.committed && emit && w.writeErr == nil && !w.failed && contentChunk(frame) {
		w.chunk()
	}
}

func (w *attemptWriter) validateEvent(frame map[string]json.RawMessage) bool {
	if !w.chat {
		return w.events.Observe(frame) == nil
	}
	if frame["error"] != nil && string(frame["error"]) != "null" {
		return true
	}
	var choices []struct {
		Index  int
		Finish string `json:"finish_reason"`
	}
	if json.Unmarshal(frame["choices"], &choices) != nil || choices == nil {
		return false
	}
	if w.finishes == nil {
		w.finishes = make(map[int]bool)
	}
	for _, choice := range choices {
		w.finishes[choice.Index] = w.finishes[choice.Index] || choice.Finish != ""
	}
	return true
}

func nextEvent(buffer *bytes.Buffer) []byte {
	data := buffer.Bytes()
	i, size := bytes.Index(data, []byte("\n\n")), 2
	if j := bytes.Index(data, []byte("\r\n\r\n")); j >= 0 && (i < 0 || j < i) {
		i, size = j, 4
	}
	if i < 0 {
		return nil
	}
	return buffer.Next(i + size)
}

func eventData(raw []byte) ([]byte, bool) {
	var data []byte
	found := false
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if chunk, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if found {
				data = append(data, '\n')
			}
			found = true
			data = append(data, bytes.TrimSpace(chunk)...)
		}
	}
	return data, found
}

func classifyStreamFailure(status int, e upstreamErrorBody) upstreamFailure {
	code := e.classifiedCode(status)
	if code == "" {
		code = "upstream_stream_error"
	}
	if status < 400 || status > 599 {
		switch code {
		case "invalid_request", "invalid_request_error", "context_length_exceeded", "previous_response_not_found", "content_policy_violation", "conversion_error", model.MissingReasoningCode:
			status = 400
		case "rate_limit_error", "rate_limit_exceeded", "usage_limit_reached":
			status = 429
		case "authentication_error":
			status = 401
		default:
			status = 502
			if e.Type == "invalid_request_error" {
				status = 400
			}
		}
	}
	return upstreamFailure{status: status, code: code, kind: e.Type}
}

func (w *attemptWriter) observe(frame map[string]json.RawMessage) (bool, map[string]json.RawMessage) {
	var kind, status string
	_ = json.Unmarshal(frame["type"], &kind)
	content := frame
	var hasResponse bool
	if raw := frame["response"]; len(raw) > 0 {
		var inner map[string]json.RawMessage
		if json.Unmarshal(raw, &inner) == nil && inner != nil {
			content = inner
			hasResponse = true
		}
	}
	if len(w.privateResponseTools) != 0 && !w.privateResponse {
		w.privateResponse = hasResponseTool(frame["item"], content["output"], w.privateResponseTools)
	}
	if w.previousID != "" && (hasResponse || !w.stream()) {
		content["previous_response_id"], _ = json.Marshal(w.previousID)
	}
	if _, ok := content["model"]; ok {
		content["model"], _ = json.Marshal(w.alias)
	}
	_ = json.Unmarshal(content["status"], &status)
	if raw := content["usage"]; len(raw) > 0 {
		if usage := parseUsage(raw); usage != nil {
			w.usage = usage
		}
	}
	if kind == "response.completed" || kind == "response.incomplete" || (!w.stream() && (status == "completed" || status == "incomplete" || len(content["output"]) > 0)) {
		w.terminal = true
		_ = json.Unmarshal(content["id"], &w.responseID)
		w.output = bytes.Clone(content["output"])
	}
	errorRaw := content["error"]
	var details struct{ Reason string }
	raw := content["incomplete_details"]
	overflow := len(raw) > 0 && json.Unmarshal(raw, &details) == nil && model.ContextFinishError(details.Reason) != nil
	failed := overflow || kind == "response.failed" || kind == "error" || status == "failed" || (len(errorRaw) > 0 && string(errorRaw) != "null")
	if failed {
		w.failed = true
		var e upstreamErrorBody
		if overflow {
			e.Type = "context_length_exceeded"
		} else {
			_ = json.Unmarshal(errorRaw, &e)
		}
		if kind == "error" && e.code() == "" {
			e.Code = frame["code"]
			_ = json.Unmarshal(frame["message"], &e.Message)
		}
		var status int
		_ = json.Unmarshal(frame["status"], &status)
		failure := classifyStreamFailure(status, e)
		w.retryStream = retryable(failure.status)
		if w.reportError != nil && w.publicRejection().Code != model.MissingReasoningCode {
			w.reportError(failure.status, failure.code, e.Message)
		}
	}
	if len(frame["response"]) > 0 {
		frame["response"], _ = json.Marshal(content)
	}
	if w.logLimit > 0 && w.stream() {
		switch {
		case failed:
			raw := frame["response"]
			if !hasResponse {
				raw, _ = json.Marshal(frame)
			}
			w.logResult = jsonLogBody(raw, w.logLimit)
		case hasResponse && (kind == "response.completed" || kind == "response.incomplete"):
			w.logResult = jsonLogBody(frame["response"], w.logLimit)
		}
	}
	switch kind {
	case "response.created", "response.in_progress", "response.failed", "error":
		return false, frame
	case "":
		if w.failed {
			return false, frame
		}
		var choices []struct {
			Delta  map[string]json.RawMessage
			Finish json.RawMessage `json:"finish_reason"`
		}
		if json.Unmarshal(frame["choices"], &choices) == nil {
			for _, choice := range choices {
				for field, value := range choice.Delta {
					if field != "role" && string(value) != "\"\"" && string(value) != "null" {
						return true, frame
					}
				}
				if len(choice.Finish) > 0 && string(choice.Finish) != "null" {
					return true, frame
				}
			}
			return false, frame
		}
	}
	return !w.failed, frame
}

func (w *attemptWriter) streamLogBody() requestlog.Body {
	if w.writeErr == nil {
		if w.logResult.State != "" {
			return w.logResult
		}
		if w.terminal && w.logCompletion != nil {
			return w.logCompletion.body()
		}
	}
	if !w.terminal || w.writeErr != nil {
		return requestlog.Body{State: requestlog.StateInterrupted}
	}
	return requestlog.Body{State: requestlog.StateNoFinal}
}

func hasResponseTool(item, output json.RawMessage, names []string) bool {
	type call struct{ Type, Name, Arguments, Input string }
	var entry call
	isPrivate := func(entry call) bool {
		if entry.Type != "function_call" && entry.Type != "custom_tool_call" {
			return false
		}
		if entry.Name == "codemode" {
			return slices.ContainsFunc(names, func(name string) bool {
				return model.ScriptMentionsTool(entry.Arguments, name) || model.ScriptMentionsTool(entry.Input, name)
			})
		}
		return slices.Contains(names, entry.Name)
	}
	if len(item) > 0 && json.Unmarshal(item, &entry) == nil && isPrivate(entry) {
		return true
	}
	var entries []call
	return len(output) > 0 && json.Unmarshal(output, &entries) == nil && slices.ContainsFunc(entries, isPrivate)
}

func parseUsage(raw json.RawMessage) *requestlog.Usage {
	var data struct {
		Input        *int64 `json:"input_tokens"`
		Prompt       *int64 `json:"prompt_tokens"`
		Output       *int64 `json:"output_tokens"`
		Completion   *int64 `json:"completion_tokens"`
		Total        *int64 `json:"total_tokens"`
		InputDetails struct {
			Cached *int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		PromptDetails struct {
			Cached *int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	usage := &requestlog.Usage{Input: data.Input, Output: data.Output, Total: data.Total, Cached: data.InputDetails.Cached}
	if usage.Input == nil {
		usage.Input = data.Prompt
	}
	if usage.Output == nil {
		usage.Output = data.Completion
	}
	if usage.Cached == nil {
		usage.Cached = data.PromptDetails.Cached
	}
	if usage.Input == nil && usage.Output == nil && usage.Total == nil && usage.Cached == nil {
		return nil
	}
	return usage
}

func (w *attemptWriter) publicRejection() Failure {
	if w.requestFailure == nil {
		return Failure{}
	}
	failure := w.requestFailure.Load()
	if failure == nil {
		return Failure{}
	}
	if failure.provider.Code == model.MissingReasoningCode {
		return failure.diagnostic
	}
	if w.desktop && failure.provider.ContextTooLargeErr {
		return describeFailure(http.StatusBadRequest, "context_length_exceeded")
	}
	return Failure{}
}

func (w *attemptWriter) emitFailure() {
	frame := map[string]any{"error": map[string]string{"type": "upstream_error", "code": "upstream_error", "message": "The upstream response stream was interrupted"}}
	if rejection := w.publicRejection(); rejection.Code != "" {
		if w.chat {
			frame["error"] = map[string]string{"type": "invalid_request_error", "code": rejection.Code, "message": rejection.Message}
		} else {
			frame = map[string]any{"type": "error", "code": rejection.Code, "message": rejection.Message}
		}
	} else if !w.chat {
		frame["type"] = "error"
	}
	raw, _ := json.Marshal(frame)
	w.emit(fmt.Appendf(nil, "data: %s\n\n", raw))
}

func (w *attemptWriter) push(raw []byte, commit bool) {
	if w.committed {
		w.emit(raw)
		return
	}
	if w.pending.Len()+len(raw) > 32<<20 {
		w.failed, w.retryStream = true, true
		return
	}
	_, _ = w.pending.Write(raw)
	if commit {
		w.commit()
	}
}

func (w *attemptWriter) commit() {
	if w.committed {
		return
	}
	w.committed = true
	if w.requestFailure != nil {
		w.requestFailure.forwardRetryHeaders(w.header)
	}
	for name, values := range w.header {
		w.target.Header()[name] = values
	}
	if w.status == 0 {
		w.status = 200
	}
	w.target.WriteHeader(w.status)
	if w.pending.Len() > 0 {
		w.emit(w.pending.Bytes())
		w.pending.Reset()
	}
}

func (w *attemptWriter) emit(raw []byte) {
	if w.writeErr != nil {
		return
	}
	_, w.writeErr = w.target.Write(raw)
	if w.stream() && w.writeErr == nil {
		if f, ok := w.target.(http.Flusher); ok {
			f.Flush()
		}
	}
}

type chainKey struct{ account, alias, id string }
type continuation struct {
	binding                    [32]byte
	native, replayable, opaque bool
	items                      []json.RawMessage
	bytes                      int
}

type continuationStore struct {
	session string
	mu      sync.Mutex
	entries map[chainKey]continuation
	order   []chainKey
	bytes   int
}

func (s *continuationStore) get(key chainKey) (continuation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.entries[key]
	return value, ok
}

func (s *continuationStore) remove(key chainKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx := slices.Index(s.order, key); idx >= 0 {
		s.bytes -= s.entries[key].bytes
		s.order = slices.Delete(s.order, idx, idx+1)
		delete(s.entries, key)
	}
}

func (s *continuationStore) put(key chainKey, value continuation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.entries[key]; ok {
		s.bytes -= old.bytes
	} else {
		s.order = append(s.order, key)
	}
	s.entries[key] = value
	s.bytes += value.bytes
	for len(s.order) > 512 || s.bytes > 64<<20 {
		first := s.order[0]
		s.order = s.order[1:]
		s.bytes -= s.entries[first].bytes
		delete(s.entries, first)
	}
}

func inputItems(body json.RawMessage) ([]json.RawMessage, bool) {
	if len(body) == 0 || string(body) == "null" {
		return nil, true
	}
	var text string
	if json.Unmarshal(body, &text) == nil {
		raw, _ := json.Marshal(map[string]string{"role": "user", "content": text})
		return []json.RawMessage{raw}, true
	}
	var list []json.RawMessage
	err := json.Unmarshal(body, &list)
	return list, err == nil
}

func makeContinuation(body map[string]json.RawMessage, prior continuation, binding [32]byte, native bool, output json.RawMessage) continuation {
	value := continuation{binding: binding, native: native, opaque: prior.opaque}
	items, valid := inputItems(body["input"])
	if !valid {
		return value
	}
	if len(body["previous_response_id"]) > 0 && string(body["previous_response_id"]) != "null" {
		if !prior.replayable {
			return value
		}
		items = append(append([]json.RawMessage{}, prior.items...), items...)
	}
	var result []json.RawMessage
	if json.Unmarshal(output, &result) != nil || result == nil {
		return value
	}
	for _, item := range result {
		var part map[string]json.RawMessage
		var kind string
		if json.Unmarshal(item, &part) != nil || json.Unmarshal(part["type"], &kind) != nil {
			return value
		}
		switch kind {
		case "message", "function_call", "custom_tool_call":
			delete(part, "id")
			raw, err := json.Marshal(part)
			if err != nil {
				return value
			}
			items = append(items, raw)
		default:
			value.opaque = true
			items = append(items, item)
		}
	}
	for _, item := range items {
		if !value.opaque {
			var head struct{ Type string }
			_ = json.Unmarshal(item, &head)
			switch head.Type {
			case "reasoning", "compaction", "item_reference":
				value.opaque = true
			}
		}
		value.bytes += len(item)
	}
	if value.bytes > MaxRequestBodyBytes {
		value.bytes = 0
		return value
	}
	value.replayable, value.items = true, items
	return value
}

func replay(body map[string]json.RawMessage, prior continuation) bool {
	items, valid := inputItems(body["input"])
	if !valid {
		return false
	}
	raw, err := json.Marshal(append(append([]json.RawMessage{}, prior.items...), items...))
	if err != nil || len(raw) > MaxRequestBodyBytes {
		return false
	}
	body["input"] = raw
	delete(body, "previous_response_id")
	return true
}

type socketWriter struct {
	warm       bool
	input      []byte
	finalError []byte
	ctx        context.Context
	conn       *websocket.Conn
	header     http.Header
	status     int
	buffer     bytes.Buffer
	err        error
}

func newSocketWriter(ctx context.Context, conn *websocket.Conn) *socketWriter {
	return &socketWriter{ctx: ctx, conn: conn, header: make(http.Header)}
}
func (w *socketWriter) Header() http.Header { return w.header }
func (w *socketWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *socketWriter) Flush() {}
func (w *socketWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	_, _ = w.buffer.Write(p)
	if strings.Contains(w.header.Get("Content-Type"), "text/event-stream") {
		for {
			i := bytes.Index(w.buffer.Bytes(), []byte("\n\n"))
			if i < 0 {
				break
			}
			if data, ok := eventData(w.buffer.Next(i + 2)); ok && json.Valid(data) {
				w.err = w.send(data)
				if w.err != nil {
					return 0, w.err
				}
			}
		}
	}
	return len(p), nil
}

func (w *socketWriter) finish() error {
	if w.err != nil {
		return w.err
	}
	if w.status >= 400 {
		var value struct {
			Error struct{ Code, Message string }
		}
		_ = json.Unmarshal(w.buffer.Bytes(), &value)
		return w.sendFinalError(socketError(w.status, value.Error.Code, value.Error.Message))
	}
	if w.buffer.Len() != 0 && !strings.Contains(w.header.Get("Content-Type"), "text/event-stream") {
		return w.sendFinalError(socketError(502, "invalid_stream", "The upstream did not return a Responses event stream"))
	}
	return nil
}

func (w *socketWriter) warmup(store *continuationStore, account, alias string, body map[string]json.RawMessage, previous continuation) bool {
	next := makeContinuation(body, previous, previous.binding, false, json.RawMessage("[]"))
	if !next.replayable {
		return false
	}
	resource := corerelay.Prewarm(alias, body)
	var responseID string
	_ = json.Unmarshal(resource["id"], &responseID)
	key := chainKey{account, alias, responseID}
	for seq, kind := range []string{"response.created", "response.completed"} {
		if seq == 1 {
			resource["status"] = json.RawMessage(`"completed"`)
			resource["completed_at"] = resource["created_at"]
			resource["usage"] = json.RawMessage(`{"input_tokens":0,"output_tokens":0,"total_tokens":0,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}`)
		}
		raw, _ := json.Marshal(map[string]any{"type": kind, "sequence_number": seq, "response": resource})
		if w.err = w.send(raw); w.err != nil {
			return true
		}
	}
	store.put(key, next)
	return true
}

func (w *socketWriter) send(data []byte) error {
	return w.conn.Write(w.ctx, websocket.MessageText, data)
}

func (w *socketWriter) sendFinalError(data []byte) error {
	if err := w.send(data); err != nil {
		return err
	}
	w.finalError = data
	return nil
}

func socketError(status int, code, message string) []byte {
	raw, _ := json.Marshal(map[string]any{"type": "error", "status": status, "error": map[string]string{"code": code, "message": message}})
	return raw
}

func sendSocketError(ctx context.Context, conn *websocket.Conn, status int, code, message string) error {
	return conn.Write(ctx, websocket.MessageText, socketError(status, code, message))
}
