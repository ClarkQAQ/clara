package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/asr"
	"clara/internal/toolchannel"
	"clara/pkg/tool"
)

const asrToolName = "speech_recognize"

// RecognizeSpeech transcribes an in-memory recording without creating a chat or file.
func (s *Service) RecognizeSpeech(ctx context.Context, account string, audio []byte) (asr.Result, error) {
	if s == nil {
		return asr.Result{}, toolchannel.ErrUnavailable
	}
	channel, err := s.ToolChannels.Resolve(ctx, account, toolchannel.ASR)
	if err != nil {
		return asr.Result{}, err
	}
	return recognizeSpeech(ctx, s.ToolChannels, account, channel, audio)
}

func recognizeSpeech(ctx context.Context, channels *toolchannel.Service, account string, channel toolchannel.Channel, data []byte) (asr.Result, error) {
	audio, err := asr.Parse(data)
	if err != nil {
		return asr.Result{}, err
	}
	provider, err := asr.New(channel.Provider, channel.Endpoint, channel.Secret)
	if err != nil {
		return asr.Result{}, err
	}
	charge, err := channels.Start(ctx, account, channel, toolchannel.ASR)
	if err != nil {
		return asr.Result{}, err
	}
	result, err := provider.Recognize(ctx, audio)
	seconds := (result.DurationMS + 999) / 1000
	return result, errors.Join(err, charge.Finish(ctx, seconds, err))
}

type asrSession struct {
	recognitionSession[asr.Result]
}

func newASRSession(channels *toolchannel.Service, account string) *asrSession {
	return &asrSession{newRecognitionSession[asr.Result](channels, account, toolchannel.ASR, asr.MaxFileBytes)}
}

func (s *asrSession) tool(files agentfs.Files) tool.Tool {
	return tool.Func(tool.Definition{
		Name:        asrToolName,
		Description: prompts.MustRender("tool-speech_recognize", nil),
		Effects:     []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true, Timeout: 10 * time.Minute,
	}, func(ctx context.Context, in struct {
		Path string `json:"path" description:"Path of a WAV or Ogg Opus recording."`
	}) (tool.Result, error) {
		result, err := s.readFile(ctx, files, in.Path, "", s.recognize)
		if errors.Is(err, agentfs.ErrFileSourceTooLarge) {
			return tool.Result{}, asr.ErrTooLarge
		}
		if err != nil {
			return tool.Result{}, err
		}
		raw, err := json.Marshal(result)
		return tool.TextResult(string(raw)), err
	})
}

func (s *asrSession) recognize(ctx context.Context, channel toolchannel.Channel, file agentfs.FileSource, _ string) (asr.Result, error) {
	return recognizeSpeech(ctx, s.channels, s.account, channel, file.Data)
}
