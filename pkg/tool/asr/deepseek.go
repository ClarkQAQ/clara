package asr

import (
	"context"
	"errors"
	"net/http"
	"time"

	"clara/pkg/tool/internal/deepseek"
)

type deepSeek struct {
	url, secret string
	timeout     time.Duration
}

func (d *deepSeek) Recognize(ctx context.Context, audio Audio) (Result, error) {
	if len(audio.data) > deepSeekBytes {
		return Result{}, ErrTooLarge
	}
	if len(audio.data) == 0 {
		return Result{}, ErrInvalid
	}
	upload := deepseek.Upload{
		URL: d.url, Secret: d.secret, Name: audio.name, Data: audio.data, Timeout: d.timeout,
	}
	var out struct {
		Error     *struct{} `json:"error"`
		RequestID string    `json:"request_id"`
		Text      *string   `json:"text"`
		Duration  int64     `json:"duration_ms"`
	}
	status, err := upload.Do(ctx, &out)
	switch {
	case errors.Is(err, context.Canceled):
		return Result{}, context.Canceled
	case errors.Is(err, context.DeadlineExceeded), status == http.StatusRequestTimeout, status == http.StatusGatewayTimeout:
		return Result{}, ErrTimeout
	case status == http.StatusBadRequest:
		return Result{}, ErrInvalid
	case status == http.StatusRequestEntityTooLarge:
		return Result{}, ErrTooLarge
	case status == http.StatusTooManyRequests, status == http.StatusServiceUnavailable:
		return Result{}, ErrBusy
	case status != http.StatusOK || err != nil || out.Error != nil:
		return Result{}, ErrUnavailable
	case out.RequestID == "" || out.Text == nil || out.Duration <= 0 || out.Duration > int64(min(audio.maxSeconds, deepSeekSeconds))*1000:
		return Result{}, ErrUnavailable
	}
	return Result{Text: *out.Text, DurationMS: out.Duration}, nil
}
