package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"clara/internal/agentfs"
	"clara/internal/db/entstore"
	"clara/internal/document"
	"clara/internal/toolchannel"
	"clara/pkg/tool"
)

const documentToolName = "document_ocr"

type documentKey struct {
	channel, path, revision, purpose string
}

type documentRead struct {
	done  chan struct{}
	pages []document.Page
	err   error
}

type documentSession struct {
	channels    *toolchannel.Service
	account     string
	privateUsed atomic.Bool
	mu          sync.Mutex
	reads       map[documentKey]*documentRead
}

func newDocumentSession(channels *toolchannel.Service, account string) *documentSession {
	return &documentSession{channels: channels, account: account, reads: make(map[documentKey]*documentRead)}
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
		pages, err := s.read(entstore.WithoutDebugLogging(ctx), files, in)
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
	source, err := files.ReadFileSource(ctx, in.Path, document.MaxFileBytes)
	if err != nil {
		return nil, err
	}
	if source.Sensitive {
		s.privateUsed.Store(true)
	}
	channel, err := s.channels.Resolve(ctx, s.account, toolchannel.Document)
	if err != nil {
		return nil, err
	}
	key := documentKey{channel.ID, source.Canonical, source.Revision, in.Purpose}
	s.mu.Lock()
	read := s.reads[key]
	if read == nil {
		read = &documentRead{done: make(chan struct{})}
		s.reads[key] = read
		go s.recognize(ctx, key, read, channel, document.Request{Name: source.Name, Data: source.Data, Purpose: in.Purpose})
	}
	s.mu.Unlock()
	source.Data = nil
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-read.done:
	}
	if read.err != nil {
		return nil, read.err
	}
	if err := files.ValidateFileSource(ctx, source, document.MaxFileBytes); err != nil {
		return nil, err
	}
	return read.pages, nil
}

func (s *documentSession) recognize(ctx context.Context, key documentKey, read *documentRead, channel toolchannel.Channel, request document.Request) {
	defer func() {
		if read.err != nil {
			s.mu.Lock()
			delete(s.reads, key)
			s.mu.Unlock()
		}
		close(read.done)
	}()
	provider, err := document.New(channel.Provider, channel.Endpoint, channel.Secret)
	if err != nil {
		read.err = err
		return
	}
	charge, err := s.channels.Start(ctx, s.account, channel, documentToolName)
	if err != nil {
		read.err = err
		return
	}
	read.pages, err = provider.Recognize(ctx, request)
	read.err = errors.Join(err, charge.Finish(ctx, int64(len(read.pages)), err))
}
