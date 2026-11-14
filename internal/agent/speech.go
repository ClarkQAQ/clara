package agent

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/db"
	"clara-cloud/internal/speech"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

var (
	ordinarySpeechDescription = prompts.MustRender("tool-speech_generate", toolRolePromptData{})
	residentSpeechDescription = prompts.MustRender("tool-speech_generate", toolRolePromptData{Resident: true})
)

func (s *Service) Synthesize(ctx context.Context, account, voice, text string) (string, error) {
	return s.synthesize(ctx, account, "", voice, text)
}

func (s *Service) synthesize(ctx context.Context, account, root, voice, text string) (string, error) {
	if s.Speech == nil || !s.Speech.Enabled() || len(text) == 0 || len(text) > 16000 {
		return "", ErrInvalid
	}
	if voice == "" {
		savedVoice, err := s.DB.For(db.Accounts).Q.AgentSpeechVoice(ctx, account)
		if err != nil {
			return "", err
		}
		voice = savedVoice
	}
	var pcm bytes.Buffer
	metadata, err := s.Speech.SynthesizeLive(ctx, voice, text, speech.Options{}, func(chunk []byte) error {
		if int64(pcm.Len())+int64(len(chunk))+64 > s.Blobs.MaxFileBytes() {
			return fmt.Errorf("synthesized audio exceeds file limit")
		}
		_, err := pcm.Write(chunk)
		return err
	})
	if err != nil {
		return "", err
	}
	wav, err := speech.EncodeWAV(pcm.Bytes(), metadata.SampleRate)
	if err != nil {
		return "", err
	}
	name := "/.agents/outputs/" + id.New("voice") + "/语音.wav"
	err = s.Blobs.Write(ctx, account, agentfs.WorkspacePath(root, name), wav, 0600, true, false)
	return name, err
}

func (s *Service) speechTool(j job) tool.Tool {
	description := ordinarySpeechDescription
	if j.kind == "clara" {
		description = residentSpeechDescription
	}
	return tool.Func(tool.Definition{Name: "speech_generate", Description: description, Effects: []tool.Effect{tool.EffectNetwork}, Timeout: 3 * time.Minute},
		func(ctx context.Context, in struct {
			Text  string `json:"text"`
			Voice string `json:"voice,omitempty"`
		}) (tool.Result, error) {
			name, err := s.synthesize(ctx, j.account, workspaceRoot(j.project), in.Voice, in.Text)
			return tool.TextResult((agentfs.Target{Scheme: "local", Path: agentfs.SpaceRoot + name}).String()), err
		})
}
