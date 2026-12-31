package relay

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/testutil"
)

func TestChannelModelProtocolUpdates(t *testing.T) {
	ctx := t.Context()
	s, channel := catalogCacheFixture(t)
	save := func(overrides, want map[string]string) {
		t.Helper()
		channel.ModelProtocols = overrides
		updated, err := s.PutChannel(ctx, audit.Actor{}, channel)
		if err != nil || !maps.Equal(updated.ModelProtocols, want) {
			t.Fatalf("saved protocols = %v, want %v, err = %v", updated.ModelProtocols, want, err)
		}
		channel = updated
	}
	check := func(model, inbound, want string) {
		t.Helper()
		dest, err := s.destination(ctx, Candidate{ChannelID: channel.ID, Model: model}, inbound)
		if err != nil || string(dest.upstream.Protocol) != want {
			t.Fatalf("%s %s -> %s, want %s, err = %v", model, inbound, dest.upstream.Protocol, want, err)
		}
	}
	dual := []string{"responses", "completions"}
	overrides := map[string]string{"primary": "completions", "secondary": "responses"}
	check("primary", "completions", "responses")
	channel.Protocols = dual
	save(overrides, overrides)
	check("primary", "responses", "completions")
	check("secondary", "completions", "responses")
	save(nil, overrides)
	channel.Models = []string{"primary"}
	save(nil, map[string]string{"primary": "completions"})
	channel.Models = []string{"primary", "secondary"}
	save(nil, map[string]string{"primary": "completions"})
	check("secondary", "completions", "completions")
	save(map[string]string{}, nil)
	check("primary", "responses", "responses")
	check("primary", "completions", "completions")
	save(overrides, overrides)
	channel.Protocols = []string{"responses"}
	save(nil, nil)
	check("primary", "completions", "responses")
	save(map[string]string{"primary": "responses"}, nil)
	for _, invalid := range []map[string]string{
		{"missing": "responses"}, {"primary": "invalid"}, {"primary": "completions"}, {"primary": ""},
	} {
		channel.ModelProtocols = invalid
		if _, err := s.PutChannel(ctx, audit.Actor{}, channel); !errors.Is(err, ErrRoute) {
			t.Fatalf("invalid protocols %v: %v", invalid, err)
		}
	}
	channel.Protocols = dual
	save(nil, nil)
}

func TestChannelModelProtocolStreamAndFailover(t *testing.T) {
	ctx := t.Context()
	s, channel := catalogCacheFixture(t)
	if err := testutil.Account(ctx, s.DB, "reader", "reader@test.local"); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model           string
			Instructions    string
			Input, Messages json.RawMessage
			Previous        string `json:"previous_response_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch body.Model {
		case "primary":
			if body.Instructions != "all requests" || strings.Contains(string(body.Input), "all requests") {
				t.Errorf("unexpected Responses prefix: %+v", body)
			}
			if r.URL.Path != "/v1/responses" || len(body.Input) == 0 || body.Messages != nil {
				t.Errorf("invalid primary request: %s %+v", r.URL.Path, body)
			}
			if body.Previous == "resp_up" {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			writeResponsesFixture(w, "primary answer")
		case "secondary":
			if strings.Count(string(body.Messages), "all requests") != 1 || strings.Contains(string(body.Messages), "agent only") {
				t.Errorf("unexpected replay prefix: %s", body.Messages)
			}
			if r.URL.Path != "/v1/chat/completions" || body.Previous != "" || body.Input != nil ||
				!strings.Contains(string(body.Messages), "primary answer") || !strings.Contains(string(body.Messages), "continue") {
				t.Errorf("invalid replay: %s %s", r.URL.Path, body.Messages)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"id":"cmpl","model":"secondary","choices":[{"index":0,"delta":{"content":"secondary answer"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		default:
			t.Errorf("unexpected model %q", body.Model)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer upstream.Close()
	channel.Endpoint = upstream.URL
	channel.Protocols = []string{"responses", "completions"}
	channel.ModelProtocols = map[string]string{"primary": "responses", "secondary": "completions"}
	if _, err := s.PutChannel(ctx, audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutModel(ctx, audit.Actor{}, Model{ID: "alias", APIEnabled: true, Automatic: true,
		AllRequestsPrompt: "all requests", AgentPrompt: "agent only",
		Candidates: []Candidate{{ChannelID: channel.ID, Model: "primary"}, {ChannelID: channel.ID, Model: "secondary"}},
	}); err != nil {
		t.Fatal(err)
	}
	send := func(path, body, text, end string) {
		t.Helper()
		out := httptest.NewRecorder()
		s.execute(out, httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body)), "reader", false, nil)
		if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), text) || !strings.Contains(out.Body.String(), end) {
			t.Fatalf("stream: %d %s", out.Code, out.Body)
		}
	}
	send("/v1/chat/completions", `{"model":"alias","messages":[{"role":"user","content":"convert"}],"stream":true}`, "primary answer", "[DONE]")
	send("/v1/responses", `{"model":"alias","input":"seed","stream":true}`, "primary answer", "response.completed")
	send("/v1/responses", `{"model":"alias","input":"continue","previous_response_id":"resp_up","stream":true}`, "secondary answer", "response.completed")
	entry := waitRequestLog(t, ctx, s.logs, func(e requestlog.Entry) bool { return e.Upstream != nil && e.Upstream.Model == "secondary" })
	var attempts []requestlog.Attempt
	if err := json.Unmarshal(entry.Attempts, &attempts); err != nil || len(attempts) != 2 ||
		attempts[0].Protocol != "responses" || attempts[0].Status != 429 || attempts[1].Protocol != "completions" ||
		entry.InboundProtocol != "responses" || entry.Upstream.Protocol != "completions" {
		t.Fatalf("protocols after failover: %s, %+v, %v", entry.Attempts, entry.Upstream, err)
	}
}
