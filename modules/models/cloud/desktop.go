package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"clara/pkg/appwire"
	"clara/pkg/model"
)

type desktopRequest struct{}

// ServeDesktopResponses uses the same catalog and gateway as the in-app Agent.
func (s *Service) ServeDesktopResponses(w http.ResponseWriter, r *http.Request, account string) {
	ctx := context.WithValue(r.Context(), desktopRequest{}, true)
	switch r.Header.Get(appwire.PromptSuggestionHeader) {
	case "source":
		ctx = model.WithSuggestionRequest(ctx, &model.SuggestionRequest{})
	case "predict":
		ctx = model.WithSuggestionRequest(ctx, &model.SuggestionRequest{Predict: true, Route: r.Header.Get(appwire.SuggestionRouteHeader)})
	}
	r = r.Clone(ctx)
	r.Header.Del(appwire.PromptSuggestionHeader)
	r.Header.Del(appwire.SuggestionRouteHeader)
	r.URL.Path, r.URL.RawPath = "/v1/responses", ""
	s.execute(w, r, account, true, nil)
}

func (m Model) supportsEffort(effort string) bool {
	return effort == "" || slices.Contains(m.Efforts, effort)
}

func (m Model) validateDesktopInput(payload map[string]json.RawMessage) (string, string) {
	var reasoning struct{ Effort string }
	if raw := payload["reasoning"]; len(raw) != 0 && json.Unmarshal(raw, &reasoning) != nil {
		return "invalid_request", "Invalid reasoning settings"
	}
	if !m.supportsEffort(reasoning.Effort) {
		return "unsupported_reasoning_effort", "This model does not support the selected reasoning effort"
	}
	if !m.supportsInput(payload["input"]) {
		return "unsupported_modality", "This model does not support the supplied input type"
	}
	return "", ""
}

func (m Model) supportsInput(input json.RawMessage) bool {
	if len(input) == 0 || string(input) == "null" {
		return true
	}
	if input[0] == '"' {
		return slices.Contains(m.Modalities, "text")
	}
	// Responses can carry media in both messages and function call results.
	var items []struct {
		Type            string
		Content, Output json.RawMessage
	}
	if json.Unmarshal(input, &items) != nil {
		return false
	}
	for _, item := range items {
		if modality, ok := strings.CutPrefix(item.Type, "input_"); ok && !slices.Contains(m.Modalities, modality) {
			return false
		}
		if !m.supportsInput(item.Content) || !m.supportsInput(item.Output) {
			return false
		}
	}
	return true
}

func writeDesktopDemo(w *attemptWriter, stream, predict bool) {
	text := "Demo reply from Clara Cloud."
	if predict {
		text = "Show me an example"
	}
	message := `{"type":"message","id":"msg_demo","role":"assistant","status":"completed","content":[{"type":"output_text","text":"` + text + `","annotations":[]}]}`
	result := `{"id":"resp_demo","object":"response","model":"demo","status":"completed","output":[` + message + `]}`
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"response.created","sequence_number":0,"response":{"id":"resp_demo","object":"response","model":"demo","status":"in_progress","output":[]}}`,
			`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_demo","role":"assistant","status":"in_progress","content":[]}}`,
			`{"type":"response.output_text.delta","sequence_number":2,"item_id":"msg_demo","output_index":0,"content_index":0,"delta":"` + text + `"}`,
			`{"type":"response.output_item.done","sequence_number":3,"output_index":0,"item":` + message + `}`,
			`{"type":"response.completed","sequence_number":4,"response":` + result + `}`,
		} {
			if _, err := w.Write([]byte("data: " + event + "\n\n")); err != nil {
				return
			}
		}
	} else {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(result))
	}
	w.finish()
	w.commit()
}
