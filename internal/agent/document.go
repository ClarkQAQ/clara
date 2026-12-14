package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"clara/internal/agentfs"
	"clara/internal/document"
	"clara/internal/toolchannel"
	"clara/pkg/tool"
)

const documentToolName = "document_ocr"

type documentSession struct {
	recognitionSession[[]document.Page]
}

func newDocumentSession(channels *toolchannel.Service, account string) *documentSession {
	return &documentSession{newRecognitionSession[[]document.Page](channels, account, toolchannel.Document, document.MaxFileBytes)}
}

type documentInput struct {
	Path      string `json:"path" description:"Workspace or attachment path of a PDF, Word document, PowerPoint or image."`
	Purpose   string `json:"purpose,omitempty" enum:"text_recognition,rich_layout_recognition" description:"Use text_recognition (default) for text or rich_layout_recognition for page layout and coordinates."`
	StartPage int    `json:"start_page,omitempty" description:"First page to return, starting at 1."`
	Limit     int    `json:"limit,omitempty" description:"Number of pages to return, default 5."`
}

func (s *documentSession) tool(files agentfs.Files) tool.Tool {
	return tool.Func(tool.Definition{
		Name:        documentToolName,
		Description: "Recognize a document or image and read its pages. The first call processes and bills the entire file. Use next_page as start_page with the same path and purpose to read more pages in this run. A finish_reason of length means the page text is incomplete.",
		Effects:     []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true, Timeout: 4 * time.Minute,
	}, func(ctx context.Context, in documentInput) (tool.Result, error) {
		if in.Purpose == "" {
			in.Purpose = document.Text
		}
		if in.StartPage < 0 || in.Limit < 0 {
			return tool.ErrorResult("Page numbers and limits must be positive."), nil
		}
		if in.Limit == 0 {
			in.Limit = 5
		}
		pages, err := s.read(ctx, files, in)
		if err != nil {
			return tool.Result{}, err
		}
		start := max(in.StartPage, 1) - 1
		if start >= len(pages) {
			return tool.ErrorResult("The requested page is outside the document."), nil
		}
		end := start + min(in.Limit, len(pages)-start)
		result := struct {
			PageCount int             `json:"page_count"`
			Pages     []document.Page `json:"pages"`
			NextPage  int             `json:"next_page,omitempty"`
		}{PageCount: len(pages), Pages: pages[start:end]}
		if end < len(pages) {
			result.NextPage = end + 1
		}
		raw, err := json.Marshal(result)
		return tool.TextResult(string(raw)), err
	})
}

func (s *documentSession) read(ctx context.Context, files agentfs.Files, in documentInput) ([]document.Page, error) {
	return s.readFile(ctx, files, in.Path, in.Purpose, s.recognize)
}

func (s *documentSession) recognize(ctx context.Context, channel toolchannel.Channel, source agentfs.FileSource, purpose string) ([]document.Page, error) {
	provider, err := document.New(channel.Provider, channel.Endpoint, channel.Secret)
	if err != nil {
		return nil, err
	}
	charge, err := s.channels.Start(ctx, s.account, channel, documentToolName)
	if err != nil {
		return nil, err
	}
	pages, err := provider.Recognize(ctx, document.Request{Name: source.Name, Data: source.Data, Purpose: purpose})
	return pages, errors.Join(err, charge.Finish(ctx, int64(len(pages)), err))
}
