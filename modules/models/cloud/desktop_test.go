package relay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/apperror"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
	"clara/pkg/model"
	"clara/pkg/model/provider"
)

func desktopResponses(ctx context.Context, s *Service, raw string) *httptest.ResponseRecorder {
	out := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/desktop/responses", strings.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	s.ServeDesktopResponses(out, r, "fixture")
	return out
}

func TestDesktopResponsesDemoProvider(t *testing.T) {
	s, _ := catalogCacheFixture(t)
	s.ModelDemo = true
	ctx := t.Context()
	if err := testutil.Account(ctx, s.DB, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop/responses" {
			t.Errorf("unexpected URL %s", r.URL.Path)
		}
		s.ServeDesktopResponses(w, r, "fixture")
	}))
	defer server.Close()
	client, err := provider.New(provider.WithBaseURL(server.URL+"/api/desktop"), provider.WithAPI(provider.APIResponses), provider.WithReasoningModels("demo"))
	if err != nil {
		t.Fatal(err)
	}
	lm, err := client.LanguageModel(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	call := model.Call{Prompt: []model.Message{model.NewDeveloperMessage("help"), model.NewUserMessage("hello")}}
	res, err := lm.Generate(ctx, call)
	if err != nil || !strings.Contains(res.Content.Text(), "Demo reply") {
		t.Fatalf("non-streamed response = %v, %v", res, err)
	}
	stream, err := lm.Stream(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	var text string
	for part := range stream {
		if part.Type == model.StreamPartTypeError {
			t.Fatal(part.Error)
		}
		if part.Type == model.StreamPartTypeTextDelta {
			text += part.Delta
		}
	}
	if text != res.Content.Text() {
		t.Fatalf("streamed reply %q, expected %q", text, res.Content.Text())
	}
}

func TestDesktopResponsesConversionAndInterruption(t *testing.T) {
	ctx := t.Context()
	s, ch := catalogCacheFixture(t)
	if err := testutil.Account(ctx, s.DB, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Model    string
			Input    string
			Effort   string `json:"reasoning_effort"`
			Messages json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Model == "secondary" {
			if r.URL.Path != "/v1/chat/completions" || req.Effort != "high" || !strings.Contains(string(req.Messages), "hello") {
				t.Errorf("invalid converted request %s %+v", r.URL.Path, req)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"id":"chat","model":"secondary","choices":[{"index":0,"delta":{"content":"converted answer"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		switch req.Input {
		case "bad key":
			w.Header().Set(apperror.HTTPCodeHeader, "login_required")
			w.WriteHeader(http.StatusUnauthorized)
		case "partial":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"partial answer"}`+"\n\n")
		default:
			writeResponsesFixture(w, "native answer")
		}
	}))
	defer upstream.Close()
	ch.Endpoint = upstream.URL
	ch.Protocols = []string{"responses", "completions"}
	ch.ModelProtocols = map[string]string{"primary": "responses", "secondary": "completions"}
	if _, err := s.PutChannel(ctx, audit.Actor{}, ch); err != nil {
		t.Fatal(err)
	}
	primary := Candidate{ChannelID: ch.ID, Model: "primary"}
	secondary := Candidate{ChannelID: ch.ID, Model: "secondary"}
	for alias, targets := range map[string][]Candidate{"native": {primary}, "chat": {secondary}, "fallback": {primary, secondary}} {
		_, err := s.PutModel(ctx, audit.Actor{}, Model{ID: alias, InternalEnabled: true, Automatic: true, Candidates: targets, Efforts: []string{"high"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ alias, stream, want string }{{"native", "true", "native answer"}, {"chat", "true", "converted answer"}, {"chat", "false", "converted answer"}} {
		out := desktopResponses(ctx, s, `{"model":"`+tc.alias+`","input":"hello","stream":`+tc.stream+`,"reasoning":{"effort":"high"}}`)
		if out.Code != 200 || !strings.Contains(out.Body.String(), tc.want) || !strings.Contains(out.Body.String(), `"model":"`+tc.alias+`"`) ||
			tc.stream == "true" && !strings.Contains(out.Body.String(), "response.completed") || tc.stream == "false" && !json.Valid(out.Body.Bytes()) {
			t.Fatalf("%+v response %d %s", tc, out.Code, out.Body)
		}
	}
	out := desktopResponses(ctx, s, `{"model":"native","input":"bad key"}`)
	if out.Code != 401 || out.Header().Get(apperror.HTTPCodeHeader) != "upstream_error" {
		t.Fatalf("upstream 401 returned %d %v %s", out.Code, out.Header(), out.Body)
	}
	before := calls.Load()
	out = desktopResponses(ctx, s, `{"model":"fallback","input":"partial","stream":true}`)
	if out.Code != 200 || !strings.Contains(out.Body.String(), "partial answer") || !strings.Contains(out.Body.String(), "upstream_error") || calls.Load() != before+1 {
		t.Fatalf("interrupted SSE: %d %s, upstream calls = %d", out.Code, out.Body, calls.Load()-before)
	}
}

func TestDesktopResponsesCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started, stopped := make(chan struct{}), make(chan struct{})
	s, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-ctx.Done():
		}
	})
	req, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		desktopResponses(req, s, `{"model":"fixture","input":"hello","stream":true}`)
	}()
	select {
	case <-started:
		stop()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("upstream did not receive cancellation")
	}
	<-done
	if log := nextTitleRelayTestLog(t, s, 0); log.State != "canceled" || log.Amount != nil {
		t.Fatalf("canceled request = %+v", log)
	}
}

func TestDesktopResponsesRequestSize(t *testing.T) {
	var calls atomic.Int32
	s, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"completed","output":[]}`)
	})
	const body = `{"model":"fixture","input":"hello"}`
	limit := s.Auth.Settings.Limits().ModelRequestBytes + 128
	_, err := s.Auth.Settings.Update(t.Context(), audit.Actor{}, s.Auth.Settings.Current().Revision, func(next *runtimesettings.Values) error {
		next.Overrides.ModelRequestBytes = limit
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	padded := body + strings.Repeat(" ", limit+1-len(body))
	for _, size := range []int{limit - 1, limit, limit + 1} {
		// Ingress counts trailing whitespace. In the serialized upstream
		// body each '<' expands to six bytes due to JSON escaping.
		n := size - len(body) + len("hello")
		expanded := strings.Replace(body, "hello", strings.Repeat("<", n/6)+strings.Repeat("x", n%6), 1)
		for _, raw := range []string{padded[:size], expanded} {
			out := desktopResponses(t.Context(), s, raw)
			if size <= limit {
				if out.Code != 200 {
					t.Fatalf("%d bytes: %d %s", size, out.Code, out.Body)
				}
			} else if out.Code != 413 || out.Header().Get(apperror.HTTPCodeHeader) != "request_too_large" || !strings.Contains(out.Body.String(), "request_too_large") {
				t.Fatalf("oversize %d bytes: %d %s", size, out.Code, out.Body)
			}
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("unexpected upstream calls %d", calls.Load())
	}
}
