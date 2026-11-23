package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"

	"clara-code/pkg/model"
)

// Failure describes a model request failure that can be shown to the owner of a run.
type Failure struct {
	Code, Message string
	HTTPStatus    int
}

type failureCaptureKey struct{}
type failureRequestKey struct{}

type failureRequest struct{ atomic.Pointer[Failure] }

type failureCapture struct {
	latest atomic.Pointer[failureRequest]
}

func captureFailure(ctx context.Context) (context.Context, *failureCapture) {
	capture := &failureCapture{}
	return context.WithValue(ctx, failureCaptureKey{}, capture), capture
}

func beginFailureRequest(ctx context.Context) context.Context {
	capture, _ := ctx.Value(failureCaptureKey{}).(*failureCapture)
	if capture == nil {
		return ctx
	}
	request := &failureRequest{}
	capture.latest.Store(request)
	return context.WithValue(ctx, failureRequestKey{}, request)
}

type modelFailure struct {
	failure Failure
	cause   error
}

func (e *modelFailure) Error() string { return e.cause.Error() }
func (e *modelFailure) Unwrap() error { return e.cause }

func (c *failureCapture) wrap(err error) error {
	if err != nil {
		if request := c.latest.Load(); request != nil {
			if failure := request.Load(); failure != nil {
				return &modelFailure{failure: *failure, cause: err}
			}
		}
	}
	return err
}

// DiagnoseFailure returns controlled diagnostic text for relay and SDK errors.
func DiagnoseFailure(err error) Failure {
	var captured *modelFailure
	if errors.As(err, &captured) {
		return captured.failure
	}
	var provider *model.ProviderError
	if errors.As(err, &provider) && provider.IsContextTooLarge() {
		return describeFailure(provider.StatusCode, "context_length_exceeded")
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return describeFailure(0, "upstream_timeout")
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || model.IsTransportError(err) {
		return describeFailure(0, "upstream_stream_interrupted")
	}
	if provider != nil && provider.StatusCode >= 400 && provider.StatusCode < 600 {
		return describeFailure(provider.StatusCode, "")
	}
	return Failure{}
}

func describeFailure(status int, code string) Failure {
	if status < 400 || status >= 600 {
		status = 0
	}
	failure := func(code, message string) Failure {
		return Failure{Code: code, Message: message, HTTPStatus: status}
	}
	switch {
	case status == http.StatusTooManyRequests || code == "rate_limit_error" || code == "rate_limit_exceeded":
		return failure("upstream_rate_limit", "The model provider is rate limiting requests. Try again later.")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return failure("upstream_access_denied", "The model provider denied access. Check the channel credentials and permissions.")
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || code == "upstream_timeout":
		return failure("upstream_timeout", "The model provider took too long to respond.")
	}
	switch code {
	case "insufficient_credit":
		return failure("insufficient_credit", "Insufficient quota and balance.")
	case "billing_unavailable":
		return failure("billing_unavailable", "Billing could not be verified. Try again later.")
	case "context_length_exceeded":
		return failure("context_length_exceeded", "The conversation exceeds the model's context limit.")
	case "upstream_connection_error":
		return failure("upstream_connection_error", "Could not connect to the model provider.")
	case "upstream_stream_interrupted", "upstream_stream_read_error":
		return failure("upstream_stream_interrupted", "The model response stream ended before completion.")
	case "invalid_upstream_response", "invalid_stream":
		return failure("invalid_upstream_response", "The model provider returned an unreadable response.")
	case "model_not_found":
		return failure("model_not_found", "This model is unavailable. Select another model.")
	case "catalog_error":
		return failure("catalog_error", "The model route is temporarily unavailable.")
	case "upstream_unavailable":
		return failure("upstream_unavailable", "No upstream channel is available for the selected model.")
	case "previous_response_not_found":
		return failure("previous_response_not_found", "The model provider could not resume this turn's context.")
	case "content_policy_violation":
		return failure("content_policy_violation", "The model provider rejected the request under its content policy.")
	}
	if status >= 400 && status < 500 {
		return failure("upstream_request_rejected", "The model provider rejected the request.")
	}
	return failure("upstream_error", "The model provider failed to process the request.")
}
