package ocr

import (
	"context"
	"fmt"
	"time"

	"clara/pkg/tool"
)

const ToolName = "clara__document__ocr"

type PageBatch struct {
	PageCount int    `json:"page_count"`
	Pages     []Page `json:"pages"`
	NextPage  int    `json:"next_page,omitempty"`
}

type Input struct {
	Path      string `json:"path" description:"Workspace or attachment path of a PDF, Word document, PowerPoint or image."`
	Purpose   string `json:"purpose,omitempty" enum:"text_recognition,rich_layout_recognition" description:"Use text_recognition (default) for text or rich_layout_recognition for page layout and coordinates."`
	StartPage int    `json:"start_page,omitempty" minimum:"0" description:"First page to return, starting at 1."`
	Limit     int    `json:"limit,omitempty" minimum:"0" description:"Requested number of pages for this batch."`
}

// Tool advertises pageLimit and uses the effective batch size returned by read.
// The host supplies the full recognition result for each continuation.
func Tool(pageLimit int, timeout time.Duration, read func(context.Context, Input) ([]Page, int, error)) tool.Tool {
	return tool.Func(tool.Definition{
		Name: ToolName, OutputSchema: tool.ResultSchema[PageBatch](),
		Description: fmt.Sprintf("Recognize a document or image. Maximum pages per batch: %d. The first call processes and bills the entire file. DeepSeek OCR accepts up to 100 MiB and 1000 pages per file. Use next_page as start_page with the same path and purpose to read more pages in this run. A finish_reason of length means the page text is incomplete.", pageLimit),
		Effects:     []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true, Timeout: timeout,
	}, func(ctx context.Context, in Input) (tool.Result, error) {
		if in.Purpose == "" {
			in.Purpose = Text
		}
		if in.StartPage < 0 || in.Limit < 0 {
			return tool.ErrorResult("start_page and limit cannot be negative."), nil
		}
		pages, batchSize, err := read(ctx, in)
		if err != nil {
			return tool.Result{}, err
		}
		if batchSize <= 0 {
			return tool.Result{}, fmt.Errorf("invalid OCR batch size %d", batchSize)
		}
		if in.Limit == 0 || in.Limit > batchSize {
			in.Limit = batchSize
		}
		start := max(in.StartPage, 1) - 1
		if start >= len(pages) {
			return tool.ErrorResult("The requested page is outside the document."), nil
		}
		end := start + min(in.Limit, len(pages)-start)
		result := PageBatch{PageCount: len(pages), Pages: pages[start:end]}
		if end < len(pages) {
			result.NextPage = end + 1
		}
		return tool.JSONResult(result)
	})
}
