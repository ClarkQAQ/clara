package recognition

import (
	"context"
	"errors"

	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/tool"
	"clara/pkg/tool/ocr"
)

const DocumentBillingKind = "document_ocr"

type DocumentSession struct {
	recognitionSession[[]ocr.Page]
}

func NewDocumentSession(channels *toolchannel.Service, account string, limits runtimesettings.ToolLimits) *DocumentSession {
	return &DocumentSession{newRecognitionSession[[]ocr.Page](channels, account, limits)}
}

func (s *DocumentSession) Tool(files agentfs.Files) tool.Tool {
	return tool.ManagedTimeout(ocr.Tool(s.advertised.OCRPages, s.advertised.OCRTimeout, func(ctx context.Context, in ocr.Input) ([]ocr.Page, int, error) {
		return s.Read(ctx, files, in)
	}))
}

func (s *DocumentSession) Read(ctx context.Context, files agentfs.Files, in ocr.Input) ([]ocr.Page, int, error) {
	channel, err := s.channels.Resolve(ctx, s.account, toolchannel.Document)
	if err != nil {
		return nil, 0, err
	}
	limits := channel.EffectiveLimits()
	ctx, cancel := context.WithTimeout(ctx, limits.OCRTimeout)
	defer cancel()
	pages, err := s.readFile(ctx, files, channel.ID, in.Path, in.Purpose, func(ctx context.Context, source agentfs.FileSource) ([]ocr.Page, error) {
		return s.Recognize(ctx, channel, ocr.Request{Name: source.Name, Data: source.Data, Purpose: in.Purpose, Timeout: limits.OCRTimeout})
	})
	return pages, limits.OCRPages, err
}

func (s *DocumentSession) Recognize(ctx context.Context, channel toolchannel.Channel, request ocr.Request) ([]ocr.Page, error) {
	provider, err := ocr.New(channel.Provider, channel.Endpoint, channel.Secret)
	if err != nil {
		return nil, err
	}
	charge, err := s.channels.Start(ctx, s.account, channel, DocumentBillingKind)
	if err != nil {
		return nil, err
	}
	pages, err := provider.Recognize(ctx, request)
	return pages, errors.Join(err, charge.Finish(ctx, int64(len(pages)), err))
}
