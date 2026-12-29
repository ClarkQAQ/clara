package model

import (
	"net/http"
	"testing"
)

func TestContextOverflowClassification(t *testing.T) {
	for _, tc := range []struct {
		status        int
		code, message string
		match         bool
	}{
		{413, "", "", true},
		{0, "", "413: request rejected", true},
		{0, "", "OpenAI API error (413): request rejected", true},
		{0, "", "line 413: request rejected", false},
		{0, "", "429: too many tokens", false},
		{502, "", "responses: HTTP 429: too many tokens", false},
		{0, "", "too many tokens (code: rate_limit_error)", false},
		{0, "", "context_window_exceeded", true},
		{400, "invalid_request_error", "Prompt is too long: 100000 tokens > 90000 maximum", true},
		{0, "request_too_large", "", true},
		{0, "model_context_window_exceeded", "", true},
		{0, "", "Your input exceeds the context window of this model", true},
		{400, "", "Range of input length should be [1, 65536]", true},
		{400, "", "The input token count (60000) exceeds the maximum number of tokens allowed (54000)", true},
		{400, "", "Prompt has 10,000 tokens, but the configured context size is 8192 tokens", true},
		{400, "", "Token limit exceeded", true},
		{400, "", "Provider error: request_too_large", true},
		{400, "", "other_request_too_large", false},
		{0, "", "Service unavailable: too many tokens", false},
		{0, "", "Too many tokens per minute", false},
		{429, "", "Rate limit exceeded: maximum context length is 50000 tokens", false},
		{0, "rate_limit_error", "prompt too long", false},
		{0, "", "Throttling error: prompt too long", false},
		{400, "", "invalid api key", false},
	} {
		if got := IsContextOverflow(tc.status, tc.code, tc.message); got != tc.match {
			t.Errorf("%+v: got %t", tc, got)
		}
	}
	err := &ProviderError{StatusCode: http.StatusBadRequest, Message: "prompt too long", TransientError: true}
	if !err.IsContextTooLarge() || err.IsRetryable() {
		t.Fatal("overflow should be compacted rather than retried as a transport fault")
	}
	err.Code = "rate_limit_error"
	if err.IsContextTooLarge() || !err.IsRetryable() {
		t.Fatal("rate limit should retain the transport retry policy")
	}
}
