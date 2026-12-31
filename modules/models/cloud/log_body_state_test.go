package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"clara/internal/selected/observability/cloud"
)

func TestRequestLogBodyMissingReasons(t *testing.T) {
	service, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		var body struct{ Input string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch body.Input {
		case "incomplete":
			_, _ = io.WriteString(w, `data: {"type":"response.incomplete","response":{"status":"incomplete","output":[],"incomplete_details":{"reason":"max_output_tokens"}}}`+"\n\n")
		case "failed":
			_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"partial"}`+"\n\n")
			_, _ = io.WriteString(w, `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"server_error"}}}`+"\n\n")
		default:
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		}
	})
	ctx := t.Context()
	limit := service.Auth.Settings.Limits().ModelRequestBytes
	if err := service.DB.RequestSetting.UpdateOneID(1).SetBodyLimitBytes(int64(limit) + 16).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	var last int64
	execute := func(t *testing.T, body io.Reader) (*httptest.ResponseRecorder, int64) {
		t.Helper()
		out := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", body)
		service.execute(out, req, "fixture", true, nil)
		item := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Sequence > last })
		last = item.Sequence
		return out, last
	}
	for _, tt := range []struct {
		name, state string
		input       io.Reader
	}{
		{"empty", requestlog.StateEmpty, strings.NewReader(" \r\n")},
		{"invalid JSON", requestlog.StateInvalidJSON, strings.NewReader(`{"model":`)},
		{"incomplete read", requestlog.StateIncomplete, io.MultiReader(strings.NewReader(`{"model":`), iotest.ErrReader(io.ErrUnexpectedEOF))},
		{"transport size limit", requestlog.StateTooLarge, strings.NewReader(strings.Repeat("x", limit+1))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, seq := execute(t, tt.input)
			want := http.StatusBadRequest
			if tt.state == requestlog.StateTooLarge {
				want = http.StatusRequestEntityTooLarge
			}
			if out.Code != want || !json.Valid(out.Body.Bytes()) {
				t.Fatalf("HTTP response = %d %q, want a JSON validation error", out.Code, out.Body.Bytes())
			}
			assertRequestBody(t, service.logs, seq, "input", tt.state, "")
			assertRequestBody(t, service.logs, seq, "output", requestlog.StateSaved, out.Body.String())
		})
	}
	t.Run("marker without terminal event", func(t *testing.T) {
		const input = `{"model":"fixture","input":"hello","stream":true}`
		out, seq := execute(t, strings.NewReader(input))
		if out.Code != http.StatusBadGateway || !json.Valid(out.Body.Bytes()) {
			t.Fatalf("HTTP response = %d %q, want an interruption error", out.Code, out.Body.Bytes())
		}
		assertRequestBody(t, service.logs, seq, "input", requestlog.StateSaved, input)
		assertRequestBody(t, service.logs, seq, "output", requestlog.StateSaved, out.Body.String())
	})
	for _, tt := range []struct{ event, body string }{
		{"incomplete", `{"incomplete_details":{"reason":"max_output_tokens"},"output":[],"status":"incomplete"}`},
		{"failed", `{"error":{"code":"server_error"},"status":"failed"}`},
	} {
		t.Run(tt.event+" final response", func(t *testing.T) {
			out, seq := execute(t, strings.NewReader(`{"model":"fixture","input":"`+tt.event+`","stream":true}`))
			if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), "event: response."+tt.event) {
				t.Fatalf("HTTP response = %d %q, want terminal event", out.Code, out.Body.Bytes())
			}
			assertRequestBody(t, service.logs, seq, "output", requestlog.StateSaved, tt.body)
		})
	}
}
