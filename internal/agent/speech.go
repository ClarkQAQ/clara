package agent

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"clara-cloud/ent"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/message"
	"clara-cloud/ent/run"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/id"
	"clara-cloud/internal/speech"
	"clara-code/pkg/tool"
)

const maxSpeechTextBytes = 16000

var (
	ordinarySpeechDescription = prompts.MustRender("tool-speech_generate", toolRolePromptData{})
	residentSpeechDescription = prompts.MustRender("tool-speech_generate", toolRolePromptData{Resident: true})
	speechAttachmentLink      = regexp.MustCompile(`!?\[(?:\\.|[^\]\\])*\]\(\s*<?attachment:[^>\s)]+>?\s*\)|<attachment:[^>\s]+>`)
)

func (s *Service) SpeechClient() *speech.Client {
	if s.SpeechRuntime != nil {
		return s.SpeechRuntime.Client()
	}
	return s.Speech
}

func (s *Service) Synthesize(ctx context.Context, account, conversation, voice, text string) (string, error) {
	return s.synthesize(ctx, account, conversation, "", voice, text)
}

// StreamMessageSpeech relays audio for a saved assistant message without creating a file.
func (s *Service) StreamMessageSpeech(ctx context.Context, client *speech.Client, accountID, conversationID, messageID, voice string, emit func(sampleRate int, pcm []byte) error) error {
	if conversationID == "" || messageID == "" {
		return ErrInvalid
	}
	row, err := s.DB.Message.Query().Where(
		message.KeyEQ(messageID), message.ConversationIDEQ(conversationID), message.RoleEQ("assistant"),
		message.HasConversationWith(conversation.AccountIDEQ(accountID)),
	).Select(message.FieldRole, message.FieldBody, message.FieldPlanProposal, message.FieldAttachment).Only(ctx)
	if err != nil {
		return err
	}
	text := MessageSpeechText(row)
	if text == "" {
		return ErrInvalid
	}
	return client.StreamPCM(ctx, client.SelectedAlias(voice), text, speech.Options{}, emit)
}

// MessageSpeechText returns the assistant's readable text without attachment cards.
func MessageSpeechText(row *ent.Message) string {
	if row.Role != "assistant" || len(row.Attachment) != 0 {
		return ""
	}
	text := row.Body
	if row.PlanProposal {
		if proposal, ok := ParseProposal(text); ok {
			text = proposal.Markdown
		}
	}
	text = strings.TrimSpace(speechAttachmentLink.ReplaceAllString(text, ""))
	if len(text) > maxSpeechTextBytes || !utf8.ValidString(text) {
		return ""
	}
	return text
}

func (s *Service) synthesize(ctx context.Context, account, conversation, turn, voice, text string) (string, error) {
	client := s.SpeechClient()
	if !client.Enabled() || conversation == "" || len(text) == 0 || len(text) > maxSpeechTextBytes {
		return "", ErrInvalid
	}
	chat, err := s.Get(ctx, account, conversation)
	if err != nil {
		return "", err
	}
	if voice == "" {
		owner, err := s.DB.AccountProfile(ctx, account)
		if err != nil {
			return "", err
		}
		voice = client.SelectedAlias(owner.SpeechVoice)
	}
	var pcm bytes.Buffer
	fileLimit := s.Blobs.MaxFileBytes()
	metadata, err := client.SynthesizeLive(ctx, voice, text, speech.Options{}, func(chunk []byte) error {
		if int64(pcm.Len())+int64(len(chunk))+64 > fileLimit {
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
	name := blob.ConversationFileRoot + "/" + id.New("voice") + "/voice.wav"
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
