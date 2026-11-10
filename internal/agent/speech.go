package agent

import (
	"bytes"
	"clara-cloud/internal/db"
	"context"
	"fmt"
	"time"

	"clara-cloud/internal/speech"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

func (s *Service) Synthesize(ctx context.Context, account, voice, text string) (string, error) {
	if s.Speech == nil || !s.Speech.Enabled() || len(text) == 0 || len(text) > 16000 {
		return "", ErrInvalid
	}
	if voice == "" {
		if err := s.DB.For(db.Accounts).QueryRowContext(ctx, "SELECT speech_voice FROM accounts WHERE id=?", account).Scan(&voice); err != nil {
			return "", err
		}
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
	err = s.Blobs.Write(ctx, account, name, wav, 0600, true, false)
	return name, err
}

func (s *Service) speechTool(j job) tool.Tool {
	return tool.Func(tool.Definition{Name: "speech_generate", Description: "Synthesize a voice clip and return its local path. Use file_send to attach it to the chat.", Effects: []tool.Effect{tool.EffectNetwork}, Timeout: 3 * time.Minute},
		func(ctx context.Context, in struct {
			Text  string `json:"text"`
			Voice string `json:"voice,omitempty"`
		}) (tool.Result, error) {
			name, err := s.Synthesize(ctx, j.account, in.Voice, in.Text)
			return tool.TextResult("local://" + name), err
		})
}
