// Package deepseek shares the multipart transport for DeepSeek file tools.
package deepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"time"

	"clara/pkg/util/httputil"
)

type Upload struct {
	URL, Secret, Name, Purpose string
	Data                       []byte
	Timeout                    time.Duration
}

// Detach as the final multipart bytes pass to the transport. The server can
// finish reading them before net/http invokes its WroteRequest callback.
type uploadBody struct {
	io.Reader
	remaining int64
	detach    func() bool
}

func (b *uploadBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.remaining -= int64(n)
	if b.remaining == 0 && b.detach != nil {
		b.detach()
	}
	return n, err
}

// Do streams the file between the multipart headers and trailer without copying it.
func (u Upload) Do(ctx context.Context, result any) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var envelope bytes.Buffer
	form := multipart.NewWriter(&envelope)
	if u.Purpose != "" {
		if err := form.WriteField("purpose", u.Purpose); err != nil {
			return 0, err
		}
	}
	if _, err := form.CreateFormFile("file", u.Name); err != nil {
		return 0, err
	}
	offset := envelope.Len()
	if err := form.Close(); err != nil {
		return 0, err
	}
	// Cancel an incomplete upload, then keep the response alive for settlement
	// even after the caller disconnects.
	requestCtx := ctx
	var stop func() bool
	if u.Timeout > 0 {
		var cancel context.CancelFunc
		requestCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), u.Timeout)
		defer cancel()
		stop = context.AfterFunc(ctx, cancel)
		defer stop()
	}
	body := &uploadBody{
		Reader:    io.MultiReader(bytes.NewReader(envelope.Bytes()[:offset]), bytes.NewReader(u.Data), bytes.NewReader(envelope.Bytes()[offset:])),
		remaining: int64(envelope.Len() + len(u.Data)),
		detach:    stop,
	}
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, u.URL, body)
	if err != nil {
		return 0, err
	}
	req.ContentLength = body.remaining
	req.Header.Set("Authorization", "Bearer "+u.Secret)
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := httputil.Client(0).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, json.NewDecoder(resp.Body).Decode(result)
}
