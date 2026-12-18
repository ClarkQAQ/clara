package agent

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/internal/runtimesettings"
	"clara/internal/speech"
	"clara/internal/toolchannel"
	"clara/pkg/tool"
)

const maxSpeechTextBytes = 16000

var speechAttachmentLink = regexp.MustCompile(`!?\[(?:\\.|[^\]\\])*\]\(\s*<?attachment:[^>\s)]+>?\s*\)|<attachment:[^>\s]+>`)

// SpeechSession pins the account, channel, voice configuration and rate for
// a single request, including synthesis that spans several upstream calls.
type SpeechSession struct {
	*speech.Client
	service *Service
	account string
	channel toolchannel.Channel
}

func (s *Service) SpeechSession(ctx context.Context, account string) (*SpeechSession, error) {
	if s == nil {
		return nil, speech.ErrNotConfigured
	}
	ch, err := s.ToolChannels.Resolve(ctx, account, toolchannel.Speech)
	if errors.Is(err, toolchannel.ErrUnavailable) {
		return nil, speech.ErrNotConfigured
	}
	if err != nil {
		return nil, err
	}
	client := speech.New(ch)
	if !client.Enabled() {
		return nil, speech.ErrNotConfigured
	}
	return &SpeechSession{Client: client, service: s, account: account, channel: ch}, nil
}

func (s *SpeechSession) generate(ctx context.Context, voice string, synthesize func() (int64, error)) error {
	if _, err := s.Resolve(voice); err != nil {
		return err
	}
	charge, err := s.service.ToolChannels.Start(ctx, s.account, s.channel, "speech")
	if err != nil {
		return err
	}
	characters, err := synthesize()
	return errors.Join(err, charge.Finish(ctx, characters, err))
}

func (s *Service) Synthesize(ctx context.Context, account, conversation, voice, text string) (string, error) {
	return s.synthesize(ctx, account, conversation, "", voice, text)
}

// StreamMessageSpeech relays audio for a saved assistant message without creating a file.
func (s *SpeechSession) StreamMessageSpeech(ctx context.Context, conversationID, messageID, voice string, emit func(sampleRate int, pcm []byte, waitForCompletion bool) error) error {
	if conversationID == "" || messageID == "" {
		return ErrInvalid
	}
	row, err := s.service.DB.Message.Query().Where(
		message.KeyEQ(messageID), message.ConversationIDEQ(conversationID), message.RoleEQ("assistant"),
		message.HasConversationWith(conversation.AccountIDEQ(s.account)),
	).Select(message.FieldRole, message.FieldBody, message.FieldPlanProposal, message.FieldAttachment, message.FieldDeliveryState).Only(ctx)
	if err != nil {
		return err
	}
	text := MessageSpeechText(row)
	if text == "" {
		return ErrInvalid
	}
	voice = s.SelectedAlias(voice)
	return s.generate(ctx, voice, func() (int64, error) {
		return s.StreamPlayback(ctx, voice, text, emit)
	})
}

// MessageSpeechText returns the assistant's readable text without embedded cards.
func MessageSpeechText(row *ent.Message) string {
	if row.Role != "assistant" || len(row.Attachment) != 0 {
		return ""
	}
	text := row.Body
	if row.PlanProposal {
		if proposal, ok := ParseProposal(text); ok {
			text = proposal.Markdown
		}
	} else if row.DeliveryState == "" && (strings.Contains(text, "```") || strings.Contains(text, "~~~")) {
		// Resident message_send deliveries display literal text, including fences.
		var fence markdownFence
		var spoken strings.Builder
		for raw := range strings.Lines(text) {
			language := fence.read(markdownLine(raw)).language
			if !strings.EqualFold(language, "clara-html") && !strings.EqualFold(language, "clara-ui") {
				spoken.WriteString(raw)
			}
		}
		text = spoken.String()
	}
	text = strings.TrimSpace(speechAttachmentLink.ReplaceAllString(text, ""))
	if len(text) > maxSpeechTextBytes || !utf8.ValidString(text) {
		return ""
	}
	return text
}

func (s *Service) synthesize(ctx context.Context, account, conversation, turn, voice, text string) (string, error) {
	if conversation == "" || strings.TrimSpace(text) == "" || len(text) > maxSpeechTextBytes || !utf8.ValidString(text) {
		return "", ErrInvalid
	}
	if _, err := s.Get(ctx, account, conversation); err != nil {
		return "", err
	}
	session, err := s.SpeechSession(ctx, account)
	if err != nil {
		return "", err
	}
	if voice == "" {
		owner, err := s.DB.AccountProfile(ctx, account)
		if err != nil {
			return "", err
		}
		voice = session.SelectedAlias(owner.SpeechVoice)
	}
	var pcm bytes.Buffer
	fileLimit := s.Blobs.MaxFileBytes()
	var sampleRate int
	write := func(rate int, chunk []byte) error {
		sampleRate = rate
		if int64(pcm.Len())+int64(len(chunk))+64 > fileLimit {
			return errors.New("synthesized audio exceeds file limit")
		}
		_, err := pcm.Write(chunk)
		return err
	}
	err = session.generate(ctx, voice, func() (int64, error) {
		return session.StreamPCM(ctx, voice, text, write)
	})
	if err != nil {
		return "", err
	}
	wav, err := speech.EncodeWAV(pcm.Bytes(), sampleRate)
	if err != nil {
		return "", err
	}
	file, err := s.Blobs.CreateChatOutput(ctx, account, conversation, "voice.wav", wav, func(tx *ent.Tx, _ blob.ChatFile) error {
		if _, err := lockOwnedConversation(ctx, s.DB, tx, account, conversation); err != nil {
			return err
		}
		if turn == "" {
			return nil
		}
		return ensureFileSendRunning(ctx, tx, conversation, turn)
	})
	return file.Path, err
}

func (s *Service) speechTool(j job, voices []runtimesettings.Voice) tool.Tool {
	aliases := make([]string, len(voices))
	for i, voice := range voices {
		aliases[i] = voice.Alias
	}
	description := prompts.MustRender("tool-speech_generate", struct {
		Resident bool
		Voices   string
	}{j.kind == "clara", strings.Join(aliases, ", ")})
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
