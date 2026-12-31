package recognition

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/tool"
	"clara/pkg/tool/asr"
	"clara/pkg/tool/media"
)

// RecognizeSpeech transcribes an in-memory recording without creating a chat or file.
func (s *Service) RecognizeSpeech(ctx context.Context, account string, audio []byte) (asr.Result, error) {
	if s == nil {
		return asr.Result{}, toolchannel.ErrUnavailable
	}
	channel, err := s.ToolChannels.Resolve(ctx, account, toolchannel.ASR)
	if err != nil {
		return asr.Result{}, err
	}
	limits := channel.EffectiveLimits()
	if _, err := asr.Parse(audio, limits.ASRBytes, limits.ASRSeconds); err != nil {
		return asr.Result{}, err
	}
	return RecognizeSpeech(ctx, s.ToolChannels, account, channel, audio, limits, nil)
}

func RecognizeSpeech(ctx context.Context, channels *toolchannel.Service, account string, channel toolchannel.Channel, data []byte, limits runtimesettings.ToolLimits, completed map[int64]asr.Result) (asr.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, limits.ASRTimeout)
	defer cancel()
	provider, err := asr.New(ctx, channel.ASRConfig())
	if err != nil {
		return asr.Result{}, err
	}
	var transcript strings.Builder
	var duration int64
	var index int64
	err = asr.Segments(ctx, channel.Provider, data, limits.ASRBytes, limits.ASRSeconds, func(audio asr.Audio, offset int64) error {
		part := index
		index++
		result, ok := completed[part]
		if !ok {
			charge, err := channels.Start(ctx, account, channel, toolchannel.ASR)
			if err != nil {
				return err
			}
			result, err = provider.Recognize(ctx, audio)
			seconds := (result.DurationMS + 999) / 1000
			if err = errors.Join(err, charge.Finish(ctx, seconds, err)); err != nil {
				if offset > 0 {
					return fmt.Errorf("recognition stopped at %d ms. Retry the same file to continue: %w", offset, err)
				}
				return err
			}
			if completed != nil {
				completed[part] = result
			}
		}
		transcript.WriteString(result.Text)
		duration += result.DurationMS
		return nil
	})
	return asr.Result{Text: transcript.String(), DurationMS: duration}, err
}

type ASRSession struct {
	recognitionSession[asr.Result]
	partial map[recognitionKey]map[int64]asr.Result
}

func NewASRSession(channels *toolchannel.Service, account string, limits runtimesettings.ToolLimits) *ASRSession {
	return &ASRSession{newRecognitionSession[asr.Result](channels, account, limits), make(map[recognitionKey]map[int64]asr.Result)}
}

func (s *ASRSession) Tool(files agentfs.Files) tool.Tool {
	return tool.ManagedTimeout(tool.Func(tool.Definition{
		Name: media.ASRName, Timeout: s.advertised.ASRTimeout, OutputSchema: tool.ResultSchema[asr.Result](),
		Description: prompts.MustRender("tool-clara__speech__recognize", s.advertised),
		Effects:     []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true,
	}, func(ctx context.Context, in media.ASRInput) (tool.Result, error) {
		result, err := s.Read(ctx, files, in.Path)
		if err != nil {
			return tool.Result{}, err
		}
		return tool.JSONResult(result)
	}))
}

func (s *ASRSession) Read(ctx context.Context, files agentfs.Files, path string) (asr.Result, error) {
	channel, err := s.channels.Resolve(ctx, s.account, toolchannel.ASR)
	if err != nil {
		return asr.Result{}, err
	}
	limits := channel.EffectiveLimits()
	ctx, cancel := context.WithTimeout(ctx, limits.ASRTimeout)
	defer cancel()
	purpose := fmt.Sprintf("%d/%d/%d", channel.Revision, limits.ASRBytes, limits.ASRSeconds)
	return s.readFile(ctx, files, channel.ID, path, purpose, func(ctx context.Context, file agentfs.FileSource) (asr.Result, error) {
		// The enclosing recognition cache serializes work on a given source version.
		key := recognitionKey{channel.ID, file.Canonical, file.Revision, purpose}
		s.mu.Lock()
		completed := s.partial[key]
		if completed == nil {
			completed = make(map[int64]asr.Result)
			s.partial[key] = completed
		}
		s.mu.Unlock()
		result, err := RecognizeSpeech(ctx, s.channels, s.account, channel, file.Data, limits, completed)
		if err == nil {
			s.mu.Lock()
			delete(s.partial, key)
			s.mu.Unlock()
		}
		return result, err
	})
}
