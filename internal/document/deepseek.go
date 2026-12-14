package document

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptrace"
	"strings"
	"time"
)

type deepSeek struct {
	url, secret string
}

func (d *deepSeek) Recognize(ctx context.Context, in Request) ([]Page, error) {
	if in.Name == "" || len(in.Data) == 0 || len(in.Data) > MaxFileBytes || (in.Purpose != Text && in.Purpose != Layout) {
		return nil, errors.New("invalid document or recognition purpose")
	}
	var envelope bytes.Buffer
	form := multipart.NewWriter(&envelope)
	if err := form.WriteField("purpose", in.Purpose); err != nil {
		return nil, err
	}
	if _, err := form.CreateFormFile("file", in.Name); err != nil {
		return nil, err
	}
	offset := envelope.Len()
	if err := form.Close(); err != nil {
		return nil, err
	}
	body := io.MultiReader(bytes.NewReader(envelope.Bytes()[:offset]), bytes.NewReader(in.Data), bytes.NewReader(envelope.Bytes()[offset:]))

	// DeepSeek keeps processing and billing completed uploads even after a disconnect.
	// Cancel an incomplete upload, then keep the response alive for settlement.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 190*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	requestCtx = httptrace.WithClientTrace(requestCtx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			stop()
		}
	}})
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, d.url, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(envelope.Len() + len(in.Data))
	req.Header.Set("Authorization", "Bearer "+d.secret)
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Error     *struct{ Message string } `json:"error"`
		Object    string                    `json:"object"`
		PageCount int                       `json:"page_count"`
		Pages     []struct {
			Index        *int    `json:"index"`
			Text         *string `json:"text"`
			FinishReason string  `json:"finish_reason"`
		} `json:"pages"`
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	if out.Error != nil || resp.StatusCode != http.StatusOK {
		message := http.StatusText(resp.StatusCode)
		if out.Error != nil && out.Error.Message != "" {
			message = strings.ReplaceAll(out.Error.Message, d.secret, "[redacted]")
		}
		return nil, fmt.Errorf("DeepSeek OCR failed (HTTP %d): %s", resp.StatusCode, message)
	}
	if err != nil {
		return nil, fmt.Errorf("read DeepSeek OCR result: %w", err)
	}
	if out.Object != "ocr.result" || out.PageCount < 1 || out.PageCount != len(out.Pages) {
		return nil, errors.New("invalid DeepSeek OCR page count")
	}
	pages := make([]Page, out.PageCount)
	for i, page := range out.Pages {
		if page.Index == nil || *page.Index != i || page.Text == nil || (page.FinishReason != "stop" && page.FinishReason != "length") {
			return nil, errors.New("invalid DeepSeek OCR page")
		}
		pages[i] = Page{Number: i + 1, Text: *page.Text, FinishReason: page.FinishReason}
	}
	return pages, nil
}
