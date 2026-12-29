// Package asr transcribes complete recordings or live PCM streams.
package asr

import (
	"context"
	"errors"
	"strings"
	"time"

	"clara/pkg/tool/audiocpp"
	"clara/pkg/util/httputil"
)

var (
	ErrInvalid     = errors.New("use mono or stereo 16-bit PCM WAV or Ogg Opus audio")
	ErrTooLarge    = errors.New("the recording exceeds the ASR request size limit")
	ErrTooLong     = errors.New("the recording exceeds the configured duration")
	ErrBusy        = errors.New("speech recognition is busy. Try again later")
	ErrTimeout     = error(timeoutError{})
	ErrUnavailable = errors.New("speech recognition failed. Try again")
)

type timeoutError struct{}

func (timeoutError) Error() string { return "speech recognition timed out. Try again" }
func (timeoutError) Unwrap() error { return context.DeadlineExceeded }

// Config identifies an ASR provider and its request timeout.
type Config struct {
	Provider, Model, Endpoint, Secret string
	Timeout                           time.Duration
}

type Result struct {
	Text       string `json:"text"`
	DurationMS int64  `json:"duration_ms"`
}

type Recognizer interface {
	Recognize(context.Context, Audio) (Result, error)
}

func New(ctx context.Context, ch Config) (Recognizer, error) {
	endpoint, secret := ch.Endpoint, ch.Secret
	switch ch.Provider {
	case "audiocpp":
		c := audiocpp.Client{Endpoint: endpoint, Model: ch.Model, HTTP: httputil.Client(ch.Timeout)}
		return &audioCPP{client: c, stream: c.Lookup(ctx, "asr").Mode == "streaming"}, ctx.Err()
	case "deepseek":
		if secret = strings.TrimSpace(secret); secret == "" {
			return nil, ErrUnavailable
		}
		endpoint = strings.TrimSuffix(strings.TrimRight(endpoint, "/"), "/v1")
		if endpoint == "" {
			endpoint = "https://api.deepseek.com"
		}
		return &deepSeek{url: endpoint + "/v1/tools/asr", secret: secret, timeout: ch.Timeout}, nil
	default:
		return nil, ErrUnavailable
	}
}
