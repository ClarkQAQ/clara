package document

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"clara/internal/deepseek"
	"clara/internal/runtimesettings"
)

type deepSeek struct {
	url, secret string
}

func (d *deepSeek) Recognize(ctx context.Context, in Request) ([]Page, error) {
	// https://api-docs.deepseek.com/zh-cn/guides/ocr/
	if d.url == "https://api.deepseek.com/v1/tools/ocr" && len(in.Data) > 100<<20 {
		return nil, errors.New("DeepSeek OCR accepts up to 100 MiB per upload. Read PDF pages with pdf_read or split the document.")
	}
	if in.Name == "" || len(in.Data) == 0 || (in.Purpose != Text && in.Purpose != Layout) {
		return nil, errors.New("invalid document or recognition purpose")
	}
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
	if in.Timeout <= 0 {
		in.Timeout = runtimesettings.ToolLimits{}.Effective().OCRTimeout
	}
	upload := deepseek.Upload{URL: d.url, Secret: d.secret, Name: in.Name, Purpose: in.Purpose, Data: in.Data, Timeout: in.Timeout}
	status, err := upload.Do(ctx, &out)
	if status == 0 {
		return nil, err
	}
	if out.Error != nil || status != http.StatusOK {
		message := http.StatusText(status)
		if out.Error != nil && out.Error.Message != "" {
			message = strings.ReplaceAll(out.Error.Message, d.secret, "[redacted]")
		}
		return nil, fmt.Errorf("DeepSeek OCR failed (HTTP %d): %s", status, message)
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
