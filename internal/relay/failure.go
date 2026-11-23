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
		return failure("upstream_rate_limit", "模型上游限流，请稍后重试。")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return failure("upstream_access_denied", "模型上游拒绝访问，请检查渠道的凭据和权限。")
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || code == "upstream_timeout":
		return failure("upstream_timeout", "等待模型上游响应超时。")
	}
	switch code {
	case "insufficient_credit":
		return failure("insufficient_credit", "可用额度和余额不足。")
	case "billing_unavailable":
		return failure("billing_unavailable", "暂时无法确认计费，请稍后重试。")
	case "context_length_exceeded":
		return failure("context_length_exceeded", "当前对话超出了模型的上下文长度限制。")
	case "upstream_connection_error":
		return failure("upstream_connection_error", "无法连接模型上游。")
	case "upstream_stream_interrupted", "upstream_stream_read_error":
		return failure("upstream_stream_interrupted", "模型的流式响应在发送完成前中断。")
	case "invalid_upstream_response", "invalid_stream":
		return failure("invalid_upstream_response", "模型上游返回了无法解析的响应。")
	case "model_not_found":
		return failure("model_not_found", "当前模型不可用，请重新选择模型。")
	case "catalog_error":
		return failure("catalog_error", "服务暂时无法读取模型路由。")
	case "upstream_unavailable":
		return failure("upstream_unavailable", "当前模型没有可用的上游渠道。")
	case "previous_response_not_found":
		return failure("previous_response_not_found", "模型上游无法续接本轮的上下文。")
	case "content_policy_violation":
		return failure("content_policy_violation", "模型上游因内容限制拒绝了本次请求。")
	}
	if status >= 400 && status < 500 {
		return failure("upstream_request_rejected", "模型上游拒绝了本次请求。")
	}
	return failure("upstream_error", "模型上游处理请求失败。")
}
