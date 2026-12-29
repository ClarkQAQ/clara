package provider

import (
	yuzu "clara/pkg/model"
	openai "clara/pkg/model/internal/wire"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
)

func TestToProviderErr_WrapsUnexpectedEOF(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
	}{
		{"direct", io.ErrUnexpectedEOF},
		{"wrapped", fmt.Errorf("read stream: %w", io.ErrUnexpectedEOF)},
		{"double_wrapped", fmt.Errorf("openai: %w", fmt.Errorf("sse: %w", io.ErrUnexpectedEOF))},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := toProviderErr(tc.err)

			var providerErr *yuzu.ProviderError
			if !errors.As(got, &providerErr) {
				t.Fatalf("toProviderErr did not wrap %v as *yuzu.ProviderError (got %T)", tc.err, got)
			}
			if !errors.Is(providerErr.Cause, io.ErrUnexpectedEOF) {
				t.Errorf("yuzu.ProviderError.Cause = %v, want chain containing io.ErrUnexpectedEOF", providerErr.Cause)
			}
			if !providerErr.IsRetryable() {
				t.Error("wrapped io.ErrUnexpectedEOF must be retryable so retry.go engages")
			}
		})
	}
}

func TestToProviderErr_PassesThroughUnrelatedErrors(t *testing.T) {
	t.Parallel()

	err := errors.New("something unrelated")
	got := toProviderErr(err)
	if !errors.Is(got, err) {
		t.Errorf("toProviderErr mutated unrelated error: got %v, want %v", got, err)
	}
}

func TestToProviderErr_PassesThroughPlainEOF(t *testing.T) {
	t.Parallel()

	got := toProviderErr(io.EOF)
	var providerErr *yuzu.ProviderError
	if errors.As(got, &providerErr) {
		t.Errorf("toProviderErr wrapped io.EOF as yuzu.ProviderError; should pass through")
	}
}

// A mid-stream in-band SSE error event must be classified as retryable when
// it reports a transient server_error, otherwise it skips retry.go entirely.
func TestToProviderErr_StreamErrorServerErrorIsRetryable(t *testing.T) {
	t.Parallel()

	streamErr := &openai.StreamError{
		Message: `received error while streaming: {"message":"Streaming response failed","type":"server_error","param":null,"code":"server_error"}`,
		Event: openai.Event{
			Data: []byte(`{"error":{"message":"Streaming response failed","type":"server_error","param":null,"code":"server_error"}}`),
		},
	}

	got := toProviderErr(streamErr)

	var providerErr *yuzu.ProviderError
	if !errors.As(got, &providerErr) {
		t.Fatalf("toProviderErr did not wrap StreamError as *yuzu.ProviderError (got %T)", got)
	}
	if !providerErr.IsRetryable() {
		t.Error("server_error stream failure must be retryable so retry.go engages")
	}
	if !providerErr.TransientError {
		t.Error("TransientError must be set for a transient stream error")
	}
	if providerErr.StatusCode != 0 {
		t.Errorf("StatusCode = %d, want 0 (no HTTP status was returned)", providerErr.StatusCode)
	}
	if providerErr.Message != "Streaming response failed" {
		t.Errorf("Message = %q, want the parsed error body message", providerErr.Message)
	}
	if !errors.Is(providerErr.Cause, streamErr) {
		t.Errorf("Cause chain must include the original *openai.StreamError")
	}
}

func TestToProviderErr_StreamErrorTransientTypes(t *testing.T) {
	t.Parallel()

	for _, errType := range []string{"server_error", "internal_error", "overloaded_error", "api_error", "rate_limit_error"} {
		t.Run(errType, func(t *testing.T) {
			t.Parallel()

			streamErr := &openai.StreamError{
				Message: "received error while streaming: ...",
				Event: openai.Event{
					Data: []byte(`{"error":{"message":"transient","type":"` + errType + `"}}`),
				},
			}

			got := toProviderErr(streamErr)

			var providerErr *yuzu.ProviderError
			if !errors.As(got, &providerErr) {
				t.Fatalf("toProviderErr did not wrap StreamError (got %T)", got)
			}
			if !providerErr.IsRetryable() {
				t.Errorf("%s stream failure must be retryable", errType)
			}
		})
	}
}

func TestToProviderErr_StreamErrorUnknownTypeIsNotRetryable(t *testing.T) {
	t.Parallel()

	streamErr := &openai.StreamError{
		Message: `received error while streaming: {"message":"bad request","type":"invalid_request_error","param":null,"code":"invalid_request_error"}`,
		Event: openai.Event{
			Data: []byte(`{"error":{"message":"bad request","type":"invalid_request_error","param":null,"code":"invalid_request_error"}}`),
		},
	}

	got := toProviderErr(streamErr)

	var providerErr *yuzu.ProviderError
	if !errors.As(got, &providerErr) {
		t.Fatalf("toProviderErr did not wrap StreamError as *yuzu.ProviderError (got %T)", got)
	}
	if providerErr.IsRetryable() {
		t.Error("a non-transient stream error type must not be retryable")
	}
}

func TestToProviderErr_StreamErrorMalformedBodyFallsBackToRawMessage(t *testing.T) {
	t.Parallel()

	streamErr := &openai.StreamError{
		Message: "received error while streaming: not json",
		Event:   openai.Event{Data: []byte("not json")},
	}

	got := toProviderErr(streamErr)

	var providerErr *yuzu.ProviderError
	if !errors.As(got, &providerErr) {
		t.Fatalf("toProviderErr did not wrap StreamError as *yuzu.ProviderError (got %T)", got)
	}
	if providerErr.Message != streamErr.Message {
		t.Errorf("Message = %q, want fallback to raw StreamError.Message %q", providerErr.Message, streamErr.Message)
	}
	if providerErr.IsRetryable() {
		t.Error("unparseable stream error body must not be assumed retryable")
	}
}

func TestContextFinishReason(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			var url string
			opts := map[string]any{"finish_reason": "model_context_window_exceeded"}
			if stream {
				server := newStreamingMockServer()
				defer server.close()
				server.prepareStreamResponse(opts)
				url = server.server.URL
			} else {
				server := newMockServer()
				defer server.close()
				server.prepareJSONResponse(opts)
				url = server.server.URL
			}
			client, err := New(WithAPIKey("fixture"), WithBaseURL(url))
			if err != nil {
				t.Fatal(err)
			}
			language, err := client.LanguageModel(t.Context(), "gpt-3.5-turbo")
			if err != nil {
				t.Fatal(err)
			}
			call := yuzu.Call{Prompt: testPrompt}
			if stream {
				parts, openErr := language.Stream(t.Context(), call)
				if openErr != nil {
					t.Fatal(openErr)
				}
				for part := range parts {
					if part.Type == yuzu.StreamPartTypeFinish {
						t.Fatal("unexpected successful finish")
					}
					if part.Type == yuzu.StreamPartTypeError {
						err = part.Error
					}
				}
			} else {
				_, err = language.Generate(t.Context(), call)
			}
			var provider *yuzu.ProviderError
			if !errors.As(err, &provider) || !provider.IsContextTooLarge() {
				t.Fatalf("expected context rejection, got %v", err)
			}
		})
	}
}

func TestResponsesIncompleteContextRejection(t *testing.T) {
	for _, tc := range []struct {
		reason string
		finish yuzu.FinishReason
	}{
		{"model_context_window_exceeded", ""},
		{"content_filter", yuzu.FinishReasonContentFilter},
		{"unknown", yuzu.FinishReasonOther},
		{"max_output_tokens", yuzu.FinishReasonLength},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			server := newMockServer()
			defer server.close()
			server.response = map[string]any{
				"id": "resp_1", "status": "incomplete",
				"incomplete_details": map[string]any{"reason": tc.reason},
				"output":             []any{map[string]any{"type": "function_call", "status": "completed", "id": "fc", "call_id": "one", "name": "write", "arguments": "{}"}},
			}
			call := yuzu.Call{Prompt: testPrompt}
			response, err := newResponsesProvider(t, server.server.URL).Generate(t.Context(), call)
			if tc.finish == "" {
				if !yuzu.IsContextOverflowError(err) || response != nil {
					t.Fatalf("Generate returned %+v, %v", response, err)
				}
			} else if err != nil || response == nil || response.FinishReason != tc.finish || len(response.Content) > 0 {
				t.Fatalf("unexpected tool result %+v, %v", response, err)
			}
			stream := newStreamingMockServer()
			defer stream.close()
			event, err := json.Marshal(map[string]any{"type": "response.incomplete", "response": server.response})
			if err != nil {
				t.Fatal(err)
			}
			stream.chunks = []string{responsesSSEEvent("response.incomplete", string(event))}
			parts, err := newResponsesProvider(t, stream.server.URL).Stream(t.Context(), call)
			if err != nil {
				t.Fatal(err)
			}
			var finish yuzu.FinishReason
			for part := range parts {
				switch part.Type {
				case yuzu.StreamPartTypeToolCall:
					t.Fatalf("incomplete response committed %+v", part)
				case yuzu.StreamPartTypeFinish:
					finish = part.FinishReason
				case yuzu.StreamPartTypeError:
					err = part.Error
				}
			}
			if finish != tc.finish || (tc.finish == "" && !yuzu.IsContextOverflowError(err)) || (tc.finish != "" && err != nil) {
				t.Fatalf("Stream returned finish=%q err=%v", finish, err)
			}
		})
	}
}
