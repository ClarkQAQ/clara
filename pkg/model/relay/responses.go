package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/coder/websocket/wsjson"

	"clara/pkg/model/relay/internal/models"
	respwire "clara/pkg/model/relay/internal/models/protocol/responses"
	"clara/pkg/util/id"
)

func (h *Handler) handleResponses(w http.ResponseWriter, r *http.Request, ws *socket) {
	var prior chainKey
	sent, failed := false, false
	emit := func(frame fields) error {
		sent = true
		kind := stringField(frame["type"])
		failed = kind == "error" || kind == "response.failed"
		if ws != nil {
			return wsjson.Write(r.Context(), ws.conn, frame)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		data, _ := json.Marshal(frame)
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", stringField(frame["type"]), data)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return err
	}
	fail := func(status int, code, message string) {
		if failed {
			if ws != nil {
				ws.chains.delete(prior)
			}
			return
		}
		if ws != nil {
			ws.chains.delete(prior)
			_ = ws.sendError(r.Context(), status, code, message)
		} else if sent {
			body, _ := json.Marshal(map[string]string{"code": code, "message": message})
			_ = emit(fields{"type": json.RawMessage(`"error"`), "error": body})
		} else {
			writeJSONError(w, status, code, message)
		}
	}

	raw, err := ReadRequestBodyLimit(w, r, h.config.MaxRequestBodyBytes)
	if tooLarge, ok := errors.AsType[*http.MaxBytesError](err); ok {
		fail(http.StatusRequestEntityTooLarge, "request_too_large", fmt.Sprintf("The model request exceeds %d bytes", tooLarge.Limit))
		return
	}
	var data fields
	if err != nil || json.Unmarshal(raw, &data) != nil || data == nil {
		fail(400, "invalid_request", "Invalid Responses request")
		return
	}
	alias := stringField(data["model"])
	prevID := stringField(data["previous_response_id"])
	if value := data["previous_response_id"]; value != nil && string(value) != "null" && prevID == "" {
		fail(400, "invalid_request", "previous_response_id must be a non-empty string")
		return
	}
	prior = requestChainKey(r, alias, prevID)
	if alias == "" {
		fail(400, "model_required", "model is required")
		return
	}
	model, upstream, err := h.model(alias)
	if err != nil {
		fail(502, "upstream_error", err.Error())
		return
	}
	warmup := false
	if ws != nil {
		if stringField(data["type"]) != "response.create" {
			fail(400, "invalid_request", "Expected response.create")
			return
		}
		if value := string(data["generate"]); value != "" && value != "false" && value != "true" {
			fail(400, "invalid_request", "generate must be a boolean")
			return
		}
		if string(data["background"]) == "true" || data["stream_options"] != nil {
			fail(400, "invalid_request", "background and stream_options are unavailable over WebSocket")
			return
		}
		if data["store"] == nil {
			data["store"] = json.RawMessage("false")
		}
		warmup = string(data["generate"]) == "false"
		delete(data, "type")
		delete(data, "generate")
		delete(data, "background")
		data["stream"] = json.RawMessage("true")
	}
	compact := r.URL.Path == "/v1/responses/compact"
	items, err := responseInput(data["input"])
	if err != nil {
		fail(400, "invalid_request", err.Error())
		return
	}
	if prevID != "" {
		var entry chainEntry
		var ok bool
		if ws != nil {
			entry, ok = ws.chains.get(prior)
		}
		if !ok && h.chains != nil {
			entry, ok = h.chains.get(prior)
		}
		if !ok {
			fail(400, previousNotFoundCode, "Previous response not found")
			return
		}
		if err := ValidateContinuation(entry.items, items); err != nil {
			fail(400, "invalid_request", err.Error())
			return
		}
		items = append(append([]json.RawMessage{}, entry.items...), items...)
		data["input"], _ = json.Marshal(items)
		delete(data, "previous_response_id")
	}
	if upstream.Protocol != ProtocolResponses {
		if compact {
			fail(400, "conversion_error", incompatible("responses/compact").Error())
			return
		}
		if err := validateFields(data, upstream.Protocol); err != nil {
			fail(400, "conversion_error", err.Error())
			return
		}
	}
	stream := string(data["stream"]) == "true" && !compact
	var result fields
	switch {
	case warmup:
		result = Prewarm(alias, data)
		for seq, kind := range []string{"response.created", "response.completed"} {
			if seq == 1 {
				result["status"] = json.RawMessage(`"completed"`)
				result["completed_at"] = result["created_at"]
			}
			value, _ := json.Marshal(result)
			name, _ := json.Marshal(kind)
			number, _ := json.Marshal(seq)
			if emit(fields{"type": name, "sequence_number": number, "response": value}) != nil {
				return
			}
		}
	case upstream.Protocol == ProtocolResponses && (h.chains != nil || compact):
		if !compact {
			normalizeToolHistory(data, items)
		}
		data["model"], _ = json.Marshal(model.Info().ID)
		resp, err := upstream.post(r, data)
		if err != nil {
			fail(502, "upstream_error", err.Error())
			return
		}
		defer resp.Body.Close()
		if compact && (resp.StatusCode == 404 || resp.StatusCode == 405 || resp.StatusCode == 501) {
			fail(400, "conversion_error", "The upstream does not support responses/compact")
			return
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if ws != nil {
				var failure respwire.ErrorEnvelope
				if json.NewDecoder(resp.Body).Decode(&failure) == nil && failure.Error.Message != "" {
					fail(resp.StatusCode, failure.Error.Code, failure.Error.Message)
				} else {
					fail(resp.StatusCode, "upstream_error", resp.Status)
				}
			} else {
				copyUpstreamError(w, resp)
			}
			return
		}
		result, err = nativeResponse(resp, alias, prevID, stream, emit)
		if err != nil {
			fail(502, "upstream_error", err.Error())
			return
		}
	default:
		var body respwire.CreateRequest
		raw, _ = json.Marshal(data)
		if err := decodeJSON(raw, &body); err != nil {
			fail(400, "conversion_error", err.Error())
			return
		}
		request, err := requestFromResponses(body, upstream.Protocol)
		if err != nil {
			fail(400, "conversion_error", err.Error())
			return
		}
		request.Model = model.Info().ID
		request.Extra = forwardOptions(data)
		body.Extra = request.Extra
		if upstream.Protocol == ProtocolCompletions && request.TextVerbosity != "" {
			request.Extra["verbosity"], _ = json.Marshal(request.TextVerbosity)
		}
		if prevID != "" {
			body.PreviousResponseID = &prevID
		}
		if stream {
			response, err := streamResponses(r.Context(), model, request, body, func(event map[string]any) error {
				value, _ := json.Marshal(event)
				var frame fields
				if err := json.Unmarshal(value, &frame); err != nil {
					return err
				}
				if event["type"] == "response.completed" || event["type"] == "response.incomplete" {
					if err := json.Unmarshal(frame["response"], &result); err != nil {
						return err
					}
				}
				return emit(frame)
			})
			if response == nil || err != nil {
				if ws != nil {
					ws.chains.delete(prior)
				}
				return
			}
		} else {
			response, err := models.Generate(r.Context(), model, request)
			if err != nil {
				fail(502, "upstream_error", err.Error())
				return
			}
			response.ID = id.New("resp")
			response.Model = alias
			value, _ := json.Marshal(responseResource(response, body))
			_ = json.Unmarshal(value, &result)
		}
	}
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		if json.NewEncoder(w).Encode(result) != nil {
			return
		}
	}
	if compact || h.chains == nil || stringField(result["id"]) == "" || stringField(result["status"]) == "failed" {
		return
	}
	cache := h.chains
	if ws != nil && string(data["store"]) != "true" {
		cache = ws.chains
	} else if string(data["store"]) == "false" {
		return
	}
	var output []json.RawMessage
	if json.Unmarshal(result["output"], &output) != nil {
		return
	}
	cache.put(requestChainKey(r, alias, stringField(result["id"])), append(items, output...))
}

// ValidateContinuation matches tool results against outstanding calls in a
// resolved Responses history and the current input.
func ValidateContinuation(history, next []json.RawMessage) error {
	calls := map[string]string{}
	for _, batch := range [][]json.RawMessage{history, next} {
		for _, raw := range batch {
			var part struct {
				Type   string
				CallID string `json:"call_id"`
			}
			if err := json.Unmarshal(raw, &part); err != nil {
				return err
			}
			switch part.Type {
			case "function_call", "custom_tool_call":
				calls[part.CallID] = part.Type
			case "function_call_output", "custom_tool_call_output":
				if part.CallID == "" || calls[part.CallID]+"_output" != part.Type {
					return fmt.Errorf("%s %q has no matching tool call", part.Type, part.CallID)
				}
				delete(calls, part.CallID)
			}
		}
	}
	return nil
}

func responseInput(raw json.RawMessage) ([]json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[0] == '"' {
		input, _ := json.Marshal(map[string]string{"role": "user", "content": stringField(raw)})
		return []json.RawMessage{input}, nil
	}
	var items []json.RawMessage
	err := json.Unmarshal(raw, &items)
	return items, err
}

func normalizeToolHistory(data fields, items []json.RawMessage) {
	if !bytes.Contains(data["input"], []byte("custom_tool_call")) {
		return
	}
	for index, item := range items {
		var part fields
		if json.Unmarshal(item, &part) == nil && stringField(part["type"]) == "custom_tool_call" && part["status"] == nil {
			part["status"] = json.RawMessage(`"completed"`)
			items[index], _ = json.Marshal(part)
		}
	}
	data["input"], _ = json.Marshal(items)
}

// Prewarm builds a response.created resource for a generate:false WebSocket
// request without dispatching inference or consuming tokens.
func Prewarm(alias string, data fields) fields {
	var body respwire.CreateRequest
	raw, _ := json.Marshal(data)
	_ = json.Unmarshal(raw, &body)
	value := responseResource(&models.Response{ID: id.New("resp"), Model: alias}, body)
	value["output"], value["status"], value["completed_at"], value["usage"] = []any{}, "in_progress", nil, nil
	raw, _ = json.Marshal(value)
	var result fields
	_ = json.Unmarshal(raw, &result)
	return result
}

func nativeResponse(resp *http.Response, alias, prevID string, stream bool, emit func(fields) error) (fields, error) {
	rewrite := func(result fields) {
		if result["model"] != nil {
			result["model"], _ = json.Marshal(alias)
		}
		if prevID != "" {
			result["previous_response_id"], _ = json.Marshal(prevID)
		}
	}
	var raw []byte
	var err error
	sse := strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream")
	if sse {
		var callback func(fields) error
		if stream {
			callback = func(frame fields) error {
				if value := frame["response"]; value != nil {
					var obj fields
					if json.Unmarshal(value, &obj) != nil || obj == nil {
						return fmt.Errorf("invalid response event")
					}
					rewrite(obj)
					frame["response"], _ = json.Marshal(obj)
				}
				return emit(frame)
			}
		}
		raw, err = readResponses(resp.Body, callback)
	} else if stream {
		return nil, fmt.Errorf("expected a Responses event stream")
	} else {
		raw, err = io.ReadAll(resp.Body)
	}
	if err != nil {
		return nil, err
	}
	var result fields
	if json.Unmarshal(raw, &result) != nil || result == nil {
		return nil, fmt.Errorf("invalid upstream response")
	}
	if sse && !stream {
		result["id"], _ = json.Marshal(id.New("resp"))
	}
	rewrite(result)
	return result, nil
}
