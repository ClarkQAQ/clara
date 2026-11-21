package agent

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/run"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/speech"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

var (
	ordinarySpeechDescription = prompts.MustRender("tool-speech_generate", toolRolePromptData{})
	residentSpeechDescription = prompts.MustRender("tool-speech_generate", toolRolePromptData{Resident: true})
)

func (s *Service) Synthesize(ctx context.Context, account, conversation, voice, text string) (string, error) {
	return s.synthesize(ctx, account, conversation, "", voice, text)
}

func (s *Service) synthesize(ctx context.Context, account, conversation, turn, voice, text string) (string, error) {
	if s.Speech == nil || !s.Speech.Enabled() || conversation == "" || len(text) == 0 || len(text) > 16000 {
		return "", ErrInvalid
	}
	chat, err := s.Get(ctx, account, conversation)
	if err != nil {
		return "", err
	}
	if voice == "" {
		owner, err := s.DB.Account.Get(ctx, account)
		if err != nil {
			return "", err
		}
		voice = owner.SpeechVoice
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
	name := blob.ConversationFileRoot + "/" + id.New("voice") + "/语音.wav"
	err = s.Blobs.WriteConversationFile(ctx, account, conversation, chat.Title, name, wav, func(tx *ent.Tx) error {
		if _, err := lockOwnedConversation(ctx, s.DB, tx, account, conversation); err != nil {
			return err
		}
		if turn == "" {
			return nil
		}
		return ensureFileSendRunning(ctx, tx, conversation, turn)
	})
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
			name, err := s.synthesize(ctx, j.account, j.conversation, j.turn, in.Voice, in.Text)
			return tool.TextResult((agentfs.Target{Scheme: "local", Path: name}).String()), err
		})
}

func ensureFileSendRunning(ctx context.Context, tx *ent.Tx, conversation, turn string) error {
	running, err := tx.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation), run.StateEQ(run.StateRunning)).Exist(ctx)
	if err == nil && !running {
		return context.Canceled
	}
	return err
}
