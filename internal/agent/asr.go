package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/asr"
	"clara/internal/runtimesettings"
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
	limits := channel.Limits.Effective()
	if _, err := asr.Parse(audio, limits.ASRBytes, limits.ASRSeconds); err != nil {
		return asr.Result{}, err
	}
	return recognizeSpeech(ctx, s.ToolChannels, account, channel, audio, limits, nil)
}

func recognizeSpeech(ctx context.Context, channels *toolchannel.Service, account string, channel toolchannel.Channel, data []byte, limits runtimesettings.ToolLimits, completed map[int64]asr.Result) (asr.Result, error) {
	provider, err := asr.New(ctx, channel)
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

type asrSession struct {
	recognitionSession[asr.Result]
	partial map[recognitionKey]map[int64]asr.Result
}

func newASRSession(channels *toolchannel.Service, account string, limits runtimesettings.ToolLimits) *asrSession {
	return &asrSession{newRecognitionSession[asr.Result](channels, account, limits), make(map[recognitionKey]map[int64]asr.Result)}
}

func (s *asrSession) tool(files agentfs.Files) tool.Tool {
	return tool.Func(tool.Definition{
		Name: asrToolName, OutputSchema: tool.ResultSchema[asr.Result](),
		Description: prompts.MustRender("tool-speech_recognize", s.advertised),
		Effects:     []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true,
	}, func(ctx context.Context, in struct {
		Path string `json:"path" description:"Path of a WAV or Ogg Opus recording."`
	}) (tool.Result, error) {
		result, err := s.read(ctx, files, in.Path)
		if err != nil {
			return tool.Result{}, err
		}
		raw, err := json.Marshal(result)
		return tool.TextResult(string(raw)), err
	})
}

func (s *asrSession) read(ctx context.Context, files agentfs.Files, path string) (asr.Result, error) {
	channel, err := s.channels.Resolve(ctx, s.account, toolchannel.ASR)
	if err != nil {
		return asr.Result{}, err
	}
	limits := channel.Limits.Effective()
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
		result, err := recognizeSpeech(ctx, s.channels, s.account, channel, file.Data, limits, completed)
		if err == nil {
			s.mu.Lock()
			delete(s.partial, key)
			s.mu.Unlock()
		}
		return result, err
	})
}
