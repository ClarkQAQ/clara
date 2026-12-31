package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"

	"clara/pkg/model"
)

// Failure describes a model request failure that can be shown to the owner of a run.
type Failure struct {
	Code, Message string
	HTTPStatus    int
}

type failureCaptureKey struct{}
type failureRequestKey struct{}

type failureRequest struct {
	atomic.Pointer[recordedFailure]
	// The request handler owns these fields. The model receives a snapshot.
	upstream upstreamFailure
	timeout  *model.OutputTimeoutError
	headers  map[string]string
}

type upstreamFailure struct {
	status     int
	code, kind string
}

type recordedFailure struct {
	diagnostic Failure
	provider   model.ProviderError
}

func (r *failureRequest) reset() {
	r.upstream = upstreamFailure{}
	r.timeout = nil
	r.headers = nil
	r.Store(nil)
}

func (r *failureRequest) setHeaders(headers http.Header) {
	r.headers = nil
	for _, name := range []string{"retry-after", "retry-after-ms", "x-should-retry"} {
		if value := headers.Get(name); value != "" {
			if r.headers == nil {
				r.headers = make(map[string]string)
			}
			r.headers[name] = value
		}
	}
}

func (r *failureRequest) forwardRetryHeaders(headers http.Header) {
	for _, name := range []string{"retry-after", "retry-after-ms"} {
		if value := r.headers[name]; value != "" {
			headers.Set(name, value)
		}
	}
}

func (r *failureRequest) record(status int, code string) {
	upstream := r.upstream
	if upstream.status >= 400 {
		status = upstream.status
	}
	if upstream.code != "" {
		code = upstream.code
	}
	diagnostic := describeFailure(status, code)
	if diagnostic.Code == "upstream_error" || diagnostic.Code == "upstream_request_rejected" {
		switch upstream.kind {
		case "authentication_error", "permission_error", "rate_limit_error":
			diagnostic = describeFailure(status, upstream.kind)
		}
	}
	provider := model.ProviderError{
		Message:            diagnostic.Message,
		StatusCode:         upstream.status,
		ResponseHeaders:    r.headers,
		ContextTooLargeErr: diagnostic.Code == "context_length_exceeded",
	}
	switch {
	case diagnostic.Code == model.MissingReasoningCode:
		provider.StatusCode = http.StatusBadRequest
		provider.Code = diagnostic.Code
	case code == "conversion_error" || code == "invalid_request" || code == "invalid_request_error" || upstream.kind == "invalid_request_error" ||
		diagnostic.Code == "context_length_exceeded" || diagnostic.Code == "content_policy_violation" || diagnostic.Code == "previous_response_not_found":
		provider.StatusCode = http.StatusBadRequest
		provider.ResponseHeaders = nil
	case provider.StatusCode < 400 && diagnostic.Code == "upstream_rate_limit":
		provider.StatusCode = http.StatusTooManyRequests
	case provider.StatusCode < 400 && diagnostic.Code == "upstream_access_denied":
		provider.StatusCode = http.StatusUnauthorized
	case provider.StatusCode < 400:
		switch diagnostic.Code {
		case "upstream_stream_interrupted", "upstream_timeout", "upstream_connection_error", "invalid_upstream_response", "catalog_error":
			provider.TransientError = true
		default:
			provider.TransientError = model.TransientStreamErrorTypes[code] || model.TransientStreamErrorTypes[upstream.kind]
		}
	}
	r.CompareAndSwap(nil, &recordedFailure{diagnostic, provider})
}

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

func (e *modelFailure) Error() string { return e.failure.Message }
func (e *modelFailure) Unwrap() error { return e.cause }

func (c *failureCapture) wrap(err error) error {
	if err != nil {
		if request := c.latest.Load(); request != nil {
			if failure := request.Load(); failure != nil {
				provider := failure.provider
				provider.Cause = &modelFailure{failure: failure.diagnostic, cause: err}
				return &provider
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
	if errors.As(err, &provider) {
		if provider.IsContextTooLarge() {
			return describeFailure(provider.StatusCode, "context_length_exceeded")
		}
		if model.IsMissingReasoning(provider.StatusCode, provider.Code, provider.Message) {
			return describeFailure(http.StatusBadRequest, model.MissingReasoningCode)
		}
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
	case status == http.StatusUnauthorized || status == http.StatusForbidden || code == "authentication_error" || code == "permission_error":
		return failure("upstream_access_denied", "The model provider denied access. Check the channel credentials and permissions.")
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || code == "upstream_timeout":
		return failure("upstream_timeout", "The model provider took too long to respond.")
	case model.IsMissingReasoning(status, code, ""):
		return failure(code, "The model provider requires reasoning from the previous tool call.")
	}
	switch code {
	case "request_too_large":
		return failure(code, "The model request exceeds its size limit.")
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
