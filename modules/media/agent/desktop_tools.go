package media

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"clara/internal/selected/channels/cloud/tools"
	mcptools "clara/internal/selected/chat/agent/mcp"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/media/agent/recognition"
	"clara/internal/selected/search/agent"
	"clara/internal/selected/storage/cloud"
	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/media"
	"clara/pkg/tool/ocr"
	"clara/pkg/util/transferidle"
)

// DesktopTools discovers only channel-backed operations. Host tools stay in Code.
func (s *Service) Tools(ctx context.Context, account string) (appwire.CloudTools, error) {
	var out appwire.CloudTools
	channels, catalog, err := s.ToolChannels.AvailableForRun(ctx, account)
	if err != nil {
		return out, err
	}
	if c, ok := channels[toolchannel.Image]; ok {
		out.Image, out.ImageTimeout = true, c.EffectiveLimits().ImageTimeout
	}
	if c, ok := channels[toolchannel.ASR]; ok {
		out.ASR, out.ASRTimeout = true, c.EffectiveLimits().ASRTimeout
	}
	if c, ok := channels[toolchannel.Document]; ok {
		limits := c.EffectiveLimits()
		out.OCRPages, out.OCRTimeout = limits.OCRPages, limits.OCRTimeout
	}
	if c, ok := channels[toolchannel.Speech]; ok {
		out.SpeechTimeout = c.EffectiveLimits().SpeechTimeout
		for _, v := range c.Voice.Voices {
			out.Voices = append(out.Voices, v.Alias)
		}
	}
	if c, ok := channels[toolchannel.Search]; ok {
		for _, t := range (web.AccountSearch{Channels: s.ToolChannels, Account: account, Selected: c}).Tools() {
			out.Tools = append(out.Tools, appwire.CloudTool{Info: t.Info(), OutputSchema: t.Info().OutputSchema})
		}
	}
	r := mcptools.New(s.ToolChannels, account, catalog)
	if r != nil {
		for _, id := range r.Names {
			entry := r.Items[id]
			info := r.Binding(id, entry.Alias).Info()
			out.Tools = append(out.Tools, appwire.CloudTool{Info: info, OutputSchema: info.OutputSchema, Server: entry.Service, Binding: id})
		}
	}
	return out, nil
}

func (s *Service) Call(ctx context.Context, account string, call appwire.ChannelCall) (appwire.ChannelResult, error) {
	ctx = transferidle.WithOwner(ctx)
	var out appwire.ChannelResult
	if !json.Valid(call.Input) || len(call.File) > 0 && int64(len(call.File)) > s.Blobs.FileLimit(blob.FileKind(call.File)) {
		return out, host.ErrInvalid
	}
	switch call.Name {
	case media.ImageName:
		var in media.ImageInput
		if json.Unmarshal(call.Input, &in) != nil || strings.TrimSpace(in.Prompt) == "" || (in.Path != "") != (len(call.File) > 0) {
			return out, host.ErrInvalid
		}
		data, err := s.ImageTools.GenerateImage(ctx, account, in, call.File)
		if err == nil && int64(len(data)) > s.Blobs.FileLimit("image") {
			return out, host.ErrInvalid
		}
		out.File = data
		return out, err
	case media.SpeechName:
		var in media.SpeechInput
		if json.Unmarshal(call.Input, &in) != nil {
			return out, host.ErrInvalid
		}
		wave, err := s.Speech.SynthesizeWAV(ctx, account, in.Voice, in.Text)
		out.File = wave
		return out, err
	case media.ASRName:
		if len(call.File) == 0 {
			return out, host.ErrInvalid
		}
		ch, err := s.ToolChannels.Resolve(ctx, account, toolchannel.ASR)
		if err != nil {
			return out, err
		}
		limits := ch.EffectiveLimits()
		result, err := recognition.RecognizeSpeech(ctx, s.ToolChannels, account, ch, call.File, limits, nil)
		if err != nil {
			return out, err
		}
		out.Output, err = tool.JSONResult(result)
		return out, err
	case ocr.ToolName:
		var in ocr.Input
		if json.Unmarshal(call.Input, &in) != nil || in.Path == "" || len(call.File) == 0 {
			return out, host.ErrInvalid
		}
		if in.Purpose == "" {
			in.Purpose = ocr.Text
		}
		if in.Purpose != ocr.Text && in.Purpose != ocr.Layout {
			return out, host.ErrInvalid
		}
		ch, err := s.ToolChannels.Resolve(ctx, account, toolchannel.Document)
		if err != nil {
			return out, err
		}
		limits := ch.EffectiveLimits()
		ctx, cancel := context.WithTimeout(ctx, limits.OCRTimeout)
		defer cancel()
		doc := recognition.NewDocumentSession(s.ToolChannels, account, limits)
		pages, err := doc.Recognize(ctx, ch, ocr.Request{Name: filepath.Base(in.Path), Data: call.File, Purpose: in.Purpose, Timeout: limits.OCRTimeout})
		if err != nil {
			return out, err
		}
		out.Output, err = tool.JSONResult(pages)
		return out, err
	}
	var item tool.Tool
	channels, catalog, err := s.ToolChannels.AvailableForRun(ctx, account)
	if err != nil {
		return out, err
	}
	if strings.HasPrefix(call.Name, "mcp__") {
		r := mcptools.New(s.ToolChannels, account, catalog)
		if r == nil {
			return out, toolchannel.ErrUnavailable
		}
		defer r.Close()
		entry, ok := r.Items[call.Binding]
		if !ok || call.Name != entry.Alias {
			return out, toolchannel.ErrChanged
		}
		item = r.Binding(call.Binding, entry.Alias)
	} else if c, ok := channels[toolchannel.Search]; ok {
		for _, t := range (web.AccountSearch{Channels: s.ToolChannels, Account: account, Selected: c}).Tools() {
			if t.Info().Name == call.Name {
				item = t
				break
			}
		}
	}
	if item == nil {
		return out, toolchannel.ErrUnavailable
	}
	out.Output, err = item.Run(ctx, model.ToolCall{Name: call.Name, Input: string(call.Input)})
	if err == nil && out.Output.ScriptValue != nil {
		out.ScriptValue, err = json.Marshal(out.Output.ScriptValue)
	}
	return out, err
}
