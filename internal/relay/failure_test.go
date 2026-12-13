package relay

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/testutil"
	"clara/pkg/core"
	"clara/pkg/model"
)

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
		{name: "HTTP authorization", upstream: []http.HandlerFunc{respond(401)}, want: Failure{"upstream_access_denied", "The model provider denied access. Check the channel credentials and permissions.", 401}},
		{name: "HTTP provider fault", upstream: []http.HandlerFunc{respond(503)}, want: Failure{"upstream_error", "The model provider failed to process the request.", 503}, retryable: true},
		{name: "timeout", upstream: []http.HandlerFunc{stall}, want: Failure{"upstream_timeout", "The model provider took too long to respond.", 502}, retryable: true},
		{name: "stream interrupted", upstream: []http.HandlerFunc{partial, success}, want: Failure{"upstream_stream_interrupted", "The model response stream ended before completion.", 502}, retryable: true},
		{name: "declared stream failure", upstream: []http.HandlerFunc{declaredFailure}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 502}, contextFull: true},
		{name: "converted declared stream failure", protocol: "completions", upstream: []http.HandlerFunc{completionFailure("context_length_exceeded")}, want: Failure{"context_length_exceeded", "The conversation exceeds the model's context limit.", 502}, contextFull: true},
		{name: "converted unknown stream failure", protocol: "completions", upstream: []http.HandlerFunc{completionFailure("unknown_error")}, want: Failure{"upstream_error", "The model provider failed to process the request.", 502}},
		{name: "converted overloaded stream", protocol: "completions", upstream: []http.HandlerFunc{completionFailure("overloaded_error")}, want: Failure{"upstream_error", "The model provider failed to process the request.", 502}, retryable: true},
		{name: "converted interrupted stream", protocol: "completions", upstream: []http.HandlerFunc{completionFailure("")}, want: Failure{"upstream_stream_interrupted", "The model response stream ended before completion.", 502}, retryable: true},
		{name: "final candidate", upstream: []http.HandlerFunc{respond(429), respond(400)}, want: Failure{"upstream_request_rejected", "The model provider rejected the request.", 400}},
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
			if tc.name == "timeout" {
				service.upstreamIdle = 25 * time.Millisecond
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
			if streamErr != nil {
				var provider *model.ProviderError
				if !errors.As(streamErr, &provider) || provider.IsRetryable() != tc.retryable || provider.IsContextTooLarge() != tc.contextFull {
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
