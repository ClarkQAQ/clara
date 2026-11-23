package apperror

import (
	"encoding/json"
	"errors"
	"strings"
)

// Detail is a stable error identifier with optional public parameters.
type Detail struct {
	Reason             string            `json:"reason"`
	Params             map[string]string `json:"params,omitempty"`
	UpstreamHTTPStatus int               `json:"upstream_http_status,omitempty"`
}

type publicError struct {
	detail  Detail
	message string
	cause   error
}

func (e *publicError) Error() string { return e.message }
func (e *publicError) Unwrap() error { return e.cause }

// New creates a public error with an English message.
func New(reason, message string) error {
	return Wrap(nil, reason, message, nil)
}

// Wrap adds public error information and preserves the cause for errors.Is.
func Wrap(cause error, reason, message string, params map[string]string) error {
	return &publicError{detail: Detail{Reason: reason, Params: params}, message: message, cause: cause}
}

// Details returns the first public error detail in the chain.
func Details(err error) (Detail, bool) {
	var public *publicError
	if !errors.As(err, &public) || public.detail.Reason == "" {
		return Detail{}, false
	}
	return public.detail, true
}

// PublicMessage returns the English public message without outer error context.
func PublicMessage(err error) string {
	var public *publicError
	if !errors.As(err, &public) {
		return ""
	}
	return public.message
}

const storedPrefix = "clara-error/v1:"

type storedError struct {
	Detail
	Message string `json:"message"`
}

// Encode stores a public error in an existing text field.
func Encode(detail Detail, english string) string {
	if detail.Reason == "" {
		return english
	}
	raw, _ := json.Marshal(storedError{Detail: detail, Message: english})
	return storedPrefix + string(raw)
}

// Decode reads a structured error or returns the original legacy text.
func Decode(value string) (english string, detail Detail) {
	raw, ok := strings.CutPrefix(value, storedPrefix)
	if !ok {
		return value, Detail{}
	}
	var stored storedError
	if err := json.Unmarshal([]byte(raw), &stored); err != nil || stored.Reason == "" {
		return value, Detail{}
	}
	return stored.Message, stored.Detail
}
