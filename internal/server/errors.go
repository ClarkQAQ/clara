package server

import (
	"strings"

	"clara-cloud/internal/apperror"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

type rpcErrorMessage struct {
	message string
	cause   error
}

func (e rpcErrorMessage) Error() string { return e.message }
func (e rpcErrorMessage) Unwrap() error { return e.cause }

func connectError(code connect.Code, err error) *connect.Error {
	message := apperror.PublicMessage(err)
	if message == "" {
		message = strings.ReplaceAll(code.String(), "_", " ")
	}
	result := connect.NewError(code, rpcErrorMessage{message: message, cause: err})
	if detail, ok := apperror.Details(err); ok {
		if wire, err := connect.NewErrorDetail(errorDetail(detail)); err == nil {
			result.AddDetail(wire)
		}
	}
	return result
}

func publicConnectError(code connect.Code, reason, message string) *connect.Error {
	return connectError(code, apperror.New(reason, message))
}

func errorDetail(detail apperror.Detail) *v1.ErrorDetail {
	if detail.Reason == "" {
		return nil
	}
	return &v1.ErrorDetail{
		Reason: detail.Reason, Params: detail.Params, UpstreamHttpStatus: uint32(detail.UpstreamHTTPStatus),
	}
}

func storedError(value string) (string, *v1.ErrorDetail) {
	message, detail := apperror.Decode(value)
	return message, errorDetail(detail)
}
