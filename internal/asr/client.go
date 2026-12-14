// Package asr transcribes complete audio recordings using a Cloud tool provider.
package asr

import (
	"context"
	"strings"

	"clara/internal/apperror"
)

const (
	MaxFileBytes = 8 << 20
	maxSeconds   = 120
)

var (
	ErrInvalid     = apperror.New("asr_audio_invalid", "Use mono or stereo 16-bit PCM WAV or Ogg Opus audio")
	ErrTooLarge    = apperror.New("asr_audio_too_large", "The audio exceeds 8 MiB")
	ErrTooLong     = apperror.New("asr_audio_too_long", "The audio exceeds 120 seconds")
	ErrBusy        = apperror.New("asr_busy", "Speech recognition is busy. Try again later")
	ErrTimeout     = apperror.Wrap(context.DeadlineExceeded, "asr_timeout", "Speech recognition timed out. Try again", nil)
	ErrUnavailable = apperror.New("asr_unavailable", "Speech recognition failed. Try again")
)

type Result struct {
	Text       string `json:"text"`
	DurationMS int64  `json:"duration_ms"`
}

type Recognizer interface {
	Recognize(context.Context, Audio) (Result, error)
}

func New(provider, endpoint, secret string) (Recognizer, error) {
	switch provider {
	case "deepseek":
		if secret = strings.TrimSpace(secret); secret == "" {
			return nil, ErrUnavailable
		}
		endpoint = strings.TrimSuffix(strings.TrimRight(endpoint, "/"), "/v1")
		if endpoint == "" {
			endpoint = "https://api.deepseek.com"
		}
		return &deepSeek{url: endpoint + "/v1/tools/asr", secret: secret}, nil
	default:
		return nil, ErrUnavailable
	}
}
