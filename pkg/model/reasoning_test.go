package model

import "testing"

func TestMissingReasoningRetry(t *testing.T) {
	const message = "The `reasoning_text` in the thinking mode must be passed back to the API."
	for _, tc := range []struct {
		status        int
		code, message string
		retry         bool
	}{
		{400, "invalid_request_error", message, true},
		{0, "", "The reasoning_content must be passed back to the API.", true},
		{400, MissingReasoningCode, "rejected", true},
		{400, "upstream_error", "The upstream rejected the model request", false},
		{400, "invalid_request_error", "Unexpected reasoning_text", false},
		{400, "invalid_request_error", "Tool output must be passed back", false},
		{400, "context_length_exceeded", message, false},
		{403, "permission_error", message, false},
	} {
		err := &ProviderError{StatusCode: tc.status, Code: tc.code, Message: tc.message}
		if err.IsRetryable() != tc.retry {
			t.Errorf("status %d, code %q, message %q: want retry %t", tc.status, tc.code, tc.message, tc.retry)
		}
	}
}
