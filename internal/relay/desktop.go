package relay

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/internal/authzen"
	"clara/internal/id"
)

// DesktopResponses serves the Cloud Agent catalog for a signed-in Desktop.
func (s *Service) DesktopResponses(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	account, err := s.Auth.AuthenticateDesktop(r.Context(), r.Header.Get("Authorization"))
	if errors.Is(err, authzen.ErrDenied) || errors.Is(err, auth.ErrNostrDisabled) || errors.Is(err, authzen.ErrUnavailable) {
		status := http.StatusForbidden
		if errors.Is(err, authzen.ErrUnavailable) {
			status = http.StatusServiceUnavailable
		}
		detail, _ := apperror.Details(err)
		_ = writeError(w, status, detail.Reason, apperror.PublicMessage(err))
		return
	}
	if errors.Is(err, auth.ErrCredentials) {
		_ = writeError(w, http.StatusUnauthorized, "unauthorized", "A desktop session is required")
		return
	}
	if err != nil {
		_ = writeError(w, http.StatusServiceUnavailable, "session_unavailable", "Desktop authorization is unavailable")
		return
	}
	if s.ModelDemo {
		serveDesktopDemo(w, r)
		return
	}
	s.execute(w, r.WithContext(WithoutRequestBodyLogging(r.Context())), account.ID, true, nil)
}

func serveDesktopDemo(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Model  string          `json:"model"`
		Input  json.RawMessage `json:"input"`
		Stream bool            `json:"stream"`
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes))
	if err != nil || json.Unmarshal(data, &request) != nil || request.Model == "" {
		_ = writeError(w, http.StatusBadRequest, "invalid_request", "A valid model and JSON request body are required")
		return
	}
	if request.Model != "demo" {
		_ = writeError(w, http.StatusNotFound, "model_not_found", "Model is unavailable")
		return
	}
	compact := r.URL.Path == "/v1/responses/compact"
	message := "Demo reply: " + desktopDemoInput(request.Input)
	if compact {
		message = "Earlier conversation summarized."
	}
	itemID := id.New("msg")
	item := map[string]any{
		"type": "message", "id": itemID, "status": "completed", "role": "assistant",
		"content": []any{map[string]any{"type": "output_text", "text": message, "annotations": []any{}}},
	}
	usage := map[string]any{
		"input_tokens": 10, "output_tokens": 5, "total_tokens": 15,
		"input_tokens_details":  map[string]int{"cached_tokens": 0},
		"output_tokens_details": map[string]int{"reasoning_tokens": 0},
	}
	now := time.Now().Unix()
	if compact {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id.New("cmp"), "object": "response.compaction", "created_at": now, "usage": usage,
			"output": []any{item, map[string]any{
				"type": "compaction", "id": id.New("cmp_item"), "encrypted_content": base64.StdEncoding.EncodeToString([]byte(message)),
			}},
		})
		return
	}
	responseID := id.New("resp")
	response := map[string]any{
		"id": responseID, "object": "response", "status": "completed", "model": "demo",
		"created_at": now, "completed_at": now, "output": []any{item}, "usage": usage,
	}
	if !request.Stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flusher := http.NewResponseController(w)
	for sequence, event := range []map[string]any{
		{"type": "response.created", "response": map[string]any{
			"id": responseID, "object": "response", "status": "in_progress", "model": "demo", "created_at": now, "output": []any{},
		}},
		{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{
			"type": "message", "id": itemID, "status": "in_progress", "role": "assistant", "content": []any{},
		}},
		{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "item_id": itemID, "delta": message},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": response},
	} {
		event["sequence_number"] = sequence
		raw, _ := json.Marshal(event)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			return
		}
		_ = flusher.Flush()
	}
}

func desktopDemoInput(input json.RawMessage) string {
	var text string
	if json.Unmarshal(input, &text) == nil {
		return text
	}
	var messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(input, &messages) != nil {
		return ""
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		var content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(messages[i].Content, &text) != nil && json.Unmarshal(messages[i].Content, &content) == nil {
			var joined strings.Builder
			for _, part := range content {
				if part.Type == "input_text" {
					joined.WriteString(part.Text)
				}
			}
			text = joined.String()
		}
		return text
	}
	return ""
}
