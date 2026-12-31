package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/testutil"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/model/provider"
)

const missingReasoningMessage = "The `reasoning_text` in the thinking mode must be passed back to the API. (request_id: private upstream response)"

func rejectMissingReasoning(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = fmt.Fprintf(w, `{"error":{"type":"invalid_request_error","message":%q}}`, missingReasoningMessage)
}

func TestAgentModelFailureDiagnostics(t *testing.T) {
	const private = "private upstream response"
	respond := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if status == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "2")
				w.Header().Set("Retry-After-Ms", "3")
				w.Header().Set("X-Should-Retry", "true")
			}
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"error":{"code":%q,"message":%q}}`, private, private)
		}
	}
	partial := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
		w.(http.Flusher).Flush()
	}
	stall := func(w http.ResponseWriter, r *http.Request) {
		partial(w, r)
		<-r.Context().Done()
	}
	declaredFailure := func(w http.ResponseWriter, r *http.Request) {
		partial(w, r)
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"error\",\"code\":\"context_length_exceeded\",\"message\":%q}\n\n", private)
	}
	messageOverflow := func(w http.ResponseWriter, r *http.Request) {
		partial(w, r)
		_, _ = io.WriteString(w, "data: {\"type\":\"error\",\"message\":\"Prompt too long\"}\n\n")
	}
	missing := Failure{model.MissingReasoningCode, "The model provider requires reasoning from the previous tool call.", http.StatusBadRequest}
	missingStream := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"error\",\"code\":\"invalid_request_error\",\"message\":%q}\n\n", missingReasoningMessage)
	}
	partialMissing := func(w http.ResponseWriter, r *http.Request) {
		partial(w, r)
		missingStream(w, r)
	}
	finishOverflow := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"model_context_window_exceeded\"}]}\n\ndata: [DONE]\n\n")
	}
	incompleteOverflow := func(w http.ResponseWriter, r *http.Request) {
		partial(w, r)
		_, _ = io.WriteString(w, `data: {"type":"response.incomplete","response":{"status":"incomplete","output":[],"incomplete_details":{"reason":"model_context_window_exceeded"}}}`+"\n\n")
	}
	completionFailure := func(code string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n")
			w.(http.Flusher).Flush()
			if code != "" {
				_, _ = fmt.Fprintf(w, "data: {\"error\":{\"code\":%q,\"message\":%q}}\n\n", code, private)
			}
		}
	}
	success := func(w http.ResponseWriter, _ *http.Request) { writeResponsesFixture(w, "\u5907\u7528\u56de\u590d") }
	promptTooLong := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"Prompt is too long: 11000 tokens > 10000 maximum"}}`)
	}
	for _, tc := range []struct {
		name        string
		protocol    string
		upstream    []http.HandlerFunc
		want        Failure
		retryable   bool
		contextFull bool
	}{
		{name: "rate limit", upstream: []http.HandlerFunc{respond(429)}, want: Failure{"upstream_rate_limit", "The model provider is rate limiting requests. Try again later.", 429}, retryable: true},
		{name: "converted rate limit", protocol: "completions", upstream: []http.HandlerFunc{respond(429)}, want: Failure{"upstream_rate_limit", "The model provider is rate limiting requests. Try again later.", 429}, retryable: true},
		{name: "HTTP timeout", upstream: []http.HandlerFunc{respond(408)}, want: Failure{"upstream_timeout", "The model provider took too long to respond.", 408}, retryable: true},
		{name: "HTTP conflict", upstream: []http.HandlerFunc{respond(409)}, want: Failure{"upstream_request_rejected", "The model provider rejected the request.", 409}, retryable: true},
		{name: "upstream size limit", upstream: []http.HandlerFunc{respond(413)}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 413}, contextFull: true},
		{name: "context without error code", upstream: []http.HandlerFunc{promptTooLong}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 400}, contextFull: true},
		{name: "HTTP authorization", upstream: []http.HandlerFunc{respond(401)}, want: Failure{"upstream_access_denied", "The model provider denied access. Check the channel credentials and permissions.", 401}},
		{name: "HTTP provider fault", upstream: []http.HandlerFunc{respond(503)}, want: Failure{"upstream_error", "The model provider failed to process the request.", 503}, retryable: true},
		{name: "timeout", upstream: []http.HandlerFunc{stall}, want: Failure{"upstream_timeout", "The model provider took too long to respond.", 502}, retryable: true},
		{name: "stream interrupted", upstream: []http.HandlerFunc{partial, success}, want: Failure{"upstream_stream_interrupted", "The model response stream ended before completion.", 502}, retryable: true},
		{name: "declared stream failure", upstream: []http.HandlerFunc{declaredFailure}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 400}, contextFull: true},
		{name: "stream overflow without code", upstream: []http.HandlerFunc{messageOverflow}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 400}, contextFull: true},
		{name: "overflow finish", protocol: "completions", upstream: []http.HandlerFunc{finishOverflow}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 400}, contextFull: true},
		{name: "overflow incomplete", upstream: []http.HandlerFunc{incompleteOverflow}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 400}, contextFull: true},
		{name: "converted declared stream failure", protocol: "completions", upstream: []http.HandlerFunc{completionFailure("context_length_exceeded")}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 400}, contextFull: true},
		{name: "converted unknown stream failure", protocol: "completions", upstream: []http.HandlerFunc{completionFailure("unknown_error")}, want: Failure{"upstream_error", "The model provider failed to process the request.", 502}},
		{name: "converted overloaded stream", protocol: "completions", upstream: []http.HandlerFunc{completionFailure("overloaded_error")}, want: Failure{"upstream_error", "The model provider failed to process the request.", 502}, retryable: true},
		{name: "converted interrupted stream", protocol: "completions", upstream: []http.HandlerFunc{completionFailure("")}, want: Failure{"upstream_stream_interrupted", "The model response stream ended before completion.", 502}, retryable: true},
		{name: "final candidate", upstream: []http.HandlerFunc{respond(429), respond(400)}, want: Failure{"upstream_request_rejected", "The model provider rejected the request.", 400}},
		{name: "missing reasoning", upstream: []http.HandlerFunc{respond(429), rejectMissingReasoning}, want: missing, retryable: true},
		{name: "converted missing reasoning", protocol: "completions", upstream: []http.HandlerFunc{rejectMissingReasoning}, want: missing, retryable: true},
		{name: "missing reasoning after partial output", upstream: []http.HandlerFunc{partialMissing, success}, want: missing, retryable: true},
		{name: "converted missing reasoning stream", protocol: "completions", upstream: []http.HandlerFunc{completionFailure(model.MissingReasoningCode)}, want: missing, retryable: true},
		{name: "missing reasoning stream fallback", upstream: []http.HandlerFunc{missingStream, success}},
		{name: "missing reasoning fallback", upstream: []http.HandlerFunc{rejectMissingReasoning, success}},
		{name: "missing reasoning then ordinary rejection", upstream: []http.HandlerFunc{rejectMissingReasoning, respond(400)}, want: Failure{"upstream_request_rejected", "The model provider rejected the request.", 400}},
		{name: "successful fallback", upstream: []http.HandlerFunc{respond(429), success}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
			database, err := testutil.Open(ctx, cfg.DataRoot)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = database.Close() })
			if err := testutil.Account(ctx, database, "one", "diagnostic@test.local"); err != nil {
				t.Fatal(err)
			}
			service, err := New(database, auth.Service{DB: database}, cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			protocol := tc.protocol
			if protocol == "" {
				protocol = "responses"
			}
			var candidates []Candidate
			for _, handler := range tc.upstream {
				upstream := httptest.NewServer(handler)
				t.Cleanup(upstream.Close)
				channel, err := service.PutChannel(ctx, audit.Actor{}, Channel{Name: upstream.URL, Endpoint: upstream.URL, Enabled: true, Protocols: []string{protocol}, Models: []string{"upstream"}})
				if err != nil {
					t.Fatal(err)
				}
				candidates = append(candidates, Candidate{ChannelID: channel.ID, Model: "upstream"})
			}
			configuration := Model{ID: "fixture", InternalEnabled: true, Candidates: candidates, Automatic: true}
			if tc.name == "timeout" {
				configuration.Limits.UpstreamIdleTimeout = 25 * time.Millisecond
			}
			_, err = service.PutModel(ctx, audit.Actor{}, configuration)
			if err != nil {
				t.Fatal(err)
			}
			language, err := service.AgentModel(ctx, "one", "fixture", "")
			if err != nil {
				t.Fatal(err)
			}
			stream, streamErr := language.Stream(WithoutRequestBodyLogging(ctx), model.Call{Prompt: []model.Message{
				{Role: model.MessageRoleUser, Content: []model.MessagePart{model.TextPart{Text: "fixture"}}},
			}})
			var answer string
			if streamErr == nil {
				for part := range stream {
					if part.Type == model.StreamPartTypeError {
						streamErr = part.Error
						break
					}
					if part.Type == model.StreamPartTypeTextDelta {
						answer += part.Delta
					}
				}
			}
			if got := DiagnoseFailure(streamErr); got != tc.want {
				t.Fatalf("failure = %+v, want %+v (original: %v)", got, tc.want, streamErr)
			}
			if tc.contextFull || tc.want == missing {
				checkDesktopRejection(t, service, private, tc.contextFull)
			}
			if streamErr != nil {
				var provider *model.ProviderError
				if !errors.As(streamErr, &provider) || provider.IsRetryable() != tc.retryable || provider.IsContextTooLarge() != tc.contextFull ||
					tc.want == missing && provider.Code != model.MissingReasoningCode {
					t.Fatalf("unexpected provider classification: %+v", provider)
				}
				if got := DiagnoseFailure(provider); got != tc.want || strings.Contains(provider.Error(), private) {
					t.Fatalf("provider diagnosis = %+v, want %+v", got, tc.want)
				}
				if tc.want.HTTPStatus == 429 {
					headers := provider.ResponseHeaders
					if len(headers) != 3 || headers["retry-after"] != "2" || headers["retry-after-ms"] != "3" || headers["x-should-retry"] != "true" {
						t.Fatalf("retry headers: %v", headers)
					}
					work, cancel := context.WithCancel(ctx)
					defer cancel()
					var delay time.Duration
					var retryFailure Failure
					_, err := core.NewAgent(language, core.WithMaxRetries(1)).Stream(work, core.AgentStreamCall{
						Prompt: "fixture",
						OnRetry: func(err *model.ProviderError, wait time.Duration) {
							delay, retryFailure = wait, DiagnoseFailure(err)
							cancel()
						},
					})
					if !errors.Is(err, context.Canceled) || delay != 3*time.Millisecond || retryFailure != tc.want {
						t.Fatalf("retry used delay %v, diagnosis %+v, returned %v", delay, retryFailure, err)
					}
				} else if len(provider.ResponseHeaders) != 0 {
					t.Fatalf("retry headers from another candidate: %v", provider.ResponseHeaders)
				}
				wrapped := &model.RetryError{Errors: []error{errors.New(private), streamErr}}
				if got := DiagnoseFailure(wrapped); got != tc.want {
					t.Fatalf("retried failure = %+v, want %+v", got, tc.want)
				}
			}
			if tc.want.Code == "" && (streamErr != nil || answer != "\u5907\u7528\u56de\u590d") {
				t.Fatalf("fallback reply = %q, error = %v", answer, streamErr)
			}
			if tc.name == "successful fallback" {
				current, err := service.model(ctx, "reader", configuration.ID, true)
				if err != nil {
					t.Fatal(err)
				}
				current.Active = 0
				if _, err := service.PutModel(ctx, audit.Actor{}, current); err != nil {
					t.Fatal(err)
				}
				localFailure := errors.New("fixture checkpoint write failed")
				_, err = core.NewAgent(language).Stream(ctx, core.AgentStreamCall{
					Messages:     []model.Message{{Role: model.MessageRoleUser, Content: []model.MessagePart{model.TextPart{Text: "fixture"}}}},
					OnStepFinish: func(core.StepResult) error { return localFailure },
				})
				if !errors.Is(err, localFailure) || DiagnoseFailure(err) != (Failure{}) {
					t.Fatalf("checkpoint failure after successful fallback was classified as relay failure: %v", err)
				}
			}
		})
	}
}

func checkDesktopRejection(t *testing.T, service *Service, private string, contextFull bool) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		service.ServeDesktopResponses(w, r, "one")
	}))
	defer server.Close()
	client, err := provider.New(provider.WithBaseURL(server.URL+"/api/desktop"), provider.WithAPI(provider.APIResponses))
	if err != nil {
		t.Fatal(err)
	}
	language, err := client.LanguageModel(t.Context(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := language.Stream(t.Context(), model.Call{Prompt: []model.Message{model.NewUserMessage("fixture")}})
	if err == nil {
		for part := range stream {
			if part.Type == model.StreamPartTypeError {
				err = part.Error
				break
			}
		}
	}
	var rejection *model.ProviderError
	if !errors.As(err, &rejection) || rejection.IsContextTooLarge() != contextFull || rejection.IsRetryable() == contextFull ||
		!contextFull && rejection.Code != model.MissingReasoningCode || rejection.StatusCode == http.StatusRequestEntityTooLarge || strings.Contains(rejection.Error(), private) {
		t.Fatalf("incorrect or unredacted desktop rejection: %v", err)
	}
}

func TestProxyBodyLimitDoesNotMasqueradeAsModelOverflow(t *testing.T) {
	var request failureRequest
	request.record(http.StatusRequestEntityTooLarge, "request_too_large")
	if got := request.Load(); got.provider.IsContextTooLarge() {
		t.Fatalf("unexpected compaction for local limit: %+v", got)
	}
}

func TestRelayFinalCandidateRetryHeaders(t *testing.T) {
	ctx := t.Context()
	service, channel := catalogCacheFixture(t)
	if err := testutil.Account(ctx, service.DB, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	key, _, err := service.Auth.RotateKey(ctx, audit.Actor{Identity: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch body.Model {
		case "primary":
			w.Header().Set("Retry-After", "2")
			w.Header().Set("Retry-After-Ms", "7")
			rejectMissingReasoning(w, r)
		case "busy":
			w.Header().Set("Retry-After", "4")
			w.WriteHeader(http.StatusTooManyRequests)
		case "down":
			w.Header().Set("Retry-After-Ms", "13")
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer upstream.Close()
	channel.Endpoint = upstream.URL
	channel.Models = []string{"primary", "busy", "down", "invalid"}
	channel.Protocols = []string{"responses", "completions"}
	channel.ModelProtocols = map[string]string{"down": "completions"}
	if _, err := service.PutChannel(ctx, audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		alias, final string
		status       int
		seconds, ms  string
	}{
		{"missing", "", 400, "2", "7"},
		{"limited", "busy", 429, "4", ""},
		{"unavailable", "down", 503, "", "13"},
		{"ordinary", "invalid", 400, "", ""},
	} {
		t.Run(tc.alias, func(t *testing.T) {
			candidates := []Candidate{{ChannelID: channel.ID, Model: "primary"}}
			if tc.final != "" {
				candidates = append(candidates, Candidate{ChannelID: channel.ID, Model: tc.final})
			}
			_, err := service.PutModel(ctx, audit.Actor{}, Model{ID: tc.alias, APIEnabled: true, InternalEnabled: true, Automatic: true, Candidates: candidates})
			if err != nil {
				t.Fatal(err)
			}
			body := `{"model":"` + tc.alias + `","input":"probe","stream":true}`
			out := httptest.NewRecorder()
			if tc.final == "" {
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+key)
				service.ServeHTTP(out, req)
			} else {
				out = desktopResponses(ctx, service, body)
			}
			if out.Code != tc.status || out.Header().Get("Retry-After") != tc.seconds || out.Header().Get("Retry-After-Ms") != tc.ms ||
				strings.Contains(out.Body.String(), model.MissingReasoningCode) != (tc.final == "") || strings.Contains(out.Body.String(), "private upstream response") {
				t.Fatalf("response = %d %v %s", out.Code, out.Header(), out.Body)
			}
			entry := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Alias == tc.alias })
			var attempts []requestlog.Attempt
			if json.Unmarshal(entry.Attempts, &attempts) != nil || len(attempts) != len(candidates) || len(attempts[0].Errors) != 1 ||
				attempts[0].Errors[0].Code != "invalid_request_error" || attempts[0].Errors[0].Message != missingReasoningMessage {
				t.Fatalf("upstream diagnostics = %s", entry.Attempts)
			}
		})
	}
}
