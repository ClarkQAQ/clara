package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"clara/internal/agentfs"
	"clara/internal/document"
	"clara/internal/runtimesettings"
	"clara/internal/toolchannel"
	"clara/pkg/tool"
)

const documentToolName = "document_ocr"

type documentSession struct {
	recognitionSession[[]document.Page]
}

type documentToolPage struct {
	PageCount int             `json:"page_count"`
	Pages     []document.Page `json:"pages"`
	NextPage  int             `json:"next_page,omitempty"`
}

func newDocumentSession(channels *toolchannel.Service, account string, limits runtimesettings.ToolLimits) *documentSession {
	return &documentSession{newRecognitionSession[[]document.Page](channels, account, limits)}
}

type documentInput struct {
	Path      string `json:"path" description:"Workspace or attachment path of a PDF, Word document, PowerPoint or image."`
	Purpose   string `json:"purpose,omitempty" enum:"text_recognition,rich_layout_recognition" description:"Use text_recognition (default) for text or rich_layout_recognition for page layout and coordinates."`
	StartPage int    `json:"start_page,omitempty" minimum:"0" description:"First page to return, starting at 1."`
	Limit     int    `json:"limit,omitempty" minimum:"0" description:"Requested number of pages for this batch."`
}

func (s *documentSession) tool(files agentfs.Files) tool.Tool {
	limits := s.advertised
	return tool.Func(tool.Definition{
		Name: documentToolName, OutputSchema: tool.ResultSchema[documentToolPage](),
		Description: fmt.Sprintf("Recognize a document or image. Maximum pages per batch: %d. The first call processes and bills the entire file. DeepSeek OCR accepts up to 100 MiB and 1000 pages per file. Use pdf_read for larger PDFs when available. Use next_page as start_page with the same path and purpose to read more pages in this run. A finish_reason of length means the page text is incomplete.", limits.OCRPages),
		Effects:     []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true, Timeout: limits.OCRTimeout,
	}, func(ctx context.Context, in documentInput) (tool.Result, error) {
		if in.Purpose == "" {
			in.Purpose = document.Text
		}
		if in.StartPage < 0 || in.Limit < 0 {
			return tool.ErrorResult("start_page and limit cannot be negative."), nil
		}
		pages, batchSize, err := s.read(ctx, files, in)
		if err != nil {
			return tool.Result{}, err
		}
		if in.Limit == 0 || in.Limit > batchSize {
			in.Limit = batchSize
		}
		start := max(in.StartPage, 1) - 1
		if start >= len(pages) {
			return tool.ErrorResult("The requested page is outside the document."), nil
		}
		end := start + min(in.Limit, len(pages)-start)
		result := documentToolPage{PageCount: len(pages), Pages: pages[start:end]}
		if end < len(pages) {
			result.NextPage = end + 1
		}
		raw, err := json.Marshal(result)
		return tool.TextResult(string(raw)), err
	})
}

func (s *documentSession) read(ctx context.Context, files agentfs.Files, in documentInput) ([]document.Page, int, error) {
	channel, err := s.channels.Resolve(ctx, s.account, toolchannel.Document)
	if err != nil {
		return nil, 0, err
	}
	limits := channel.Limits.Effective()
	ctx, cancel := context.WithTimeout(ctx, limits.OCRTimeout)
	defer cancel()
	pages, err := s.readFile(ctx, files, channel.ID, in.Path, in.Purpose, func(ctx context.Context, source agentfs.FileSource) ([]document.Page, error) {
		return s.recognize(ctx, channel, document.Request{Name: source.Name, Data: source.Data, Purpose: in.Purpose, Timeout: limits.OCRTimeout})
	})
	return pages, limits.OCRPages, err
}

func (s *documentSession) recognize(ctx context.Context, channel toolchannel.Channel, request document.Request) ([]document.Page, error) {
	provider, err := document.New(channel.Provider, channel.Endpoint, channel.Secret)
	if err != nil {
		return nil, err
	}
	charge, err := s.channels.Start(ctx, s.account, channel, documentToolName)
	if err != nil {
		return nil, err
	}
	pages, err := provider.Recognize(ctx, request)
	return pages, errors.Join(err, charge.Finish(ctx, int64(len(pages)), err))
}
