package speech

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/internal/selected/channels/cloud/tools"
	chats "clara/internal/selected/chat/cloud"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompts"
	turnstate "clara/internal/selected/chat/cloud/turn"
	imagetools "clara/internal/selected/media/agent/image"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/tool"
	"clara/pkg/tool/audio"
	"clara/pkg/tool/media"
	"clara/pkg/tool/tts"
	"clara/pkg/util/transferidle"
)

var speechAttachmentLink = regexp.MustCompile(`!?\[(?:\\.|[^\]\\])*\]\(\s*<?attachment:[^>\s)]+>?\s*\)|<attachment:[^>\s]+>`)

// SpeechSession pins the account, channel, voice configuration and rate for
// a single request, including synthesis that spans several upstream calls.
type SpeechSession struct {
	*tts.Client
	service      *Service
	account      string
	channel      toolchannel.Channel
	segmentBytes int
}

func (s *Service) SpeechSession(ctx context.Context, account string) (*SpeechSession, error) {
	if s == nil {
		return nil, tts.ErrNotConfigured
	}
	ch, err := s.ToolChannels.Resolve(ctx, account, toolchannel.Speech)
	if errors.Is(err, toolchannel.ErrUnavailable) {
		return nil, tts.ErrNotConfigured
	}
	if err != nil {
		return nil, err
	}
	client := tts.New(ch.SpeechConfig())
	if !client.Enabled() {
		return nil, tts.ErrNotConfigured
	}
	return &SpeechSession{Client: client, service: s, account: account, channel: ch, segmentBytes: ch.EffectiveLimits().SpeechBytes}, nil
}

func (s *SpeechSession) Generate(ctx context.Context, voice, text string, synthesize func(string) (int64, error)) error {
	if _, err := s.Resolve(voice); err != nil {
		return err
	}
	charge, err := s.service.ToolChannels.Start(ctx, s.account, s.channel, "speech")
	if err != nil {
		return err
	}
	var characters int64
	for text != "" {
		if err = ctx.Err(); err != nil {
			break
		}
		end := min(len(text), s.segmentBytes)
		if end < len(text) {
			for end > 0 && !utf8.RuneStart(text[end]) {
				end--
			}
			if end == 0 {
				err = host.ErrInvalid
				break
			}
			if at := strings.LastIndexAny(text[:end], ".!?。！？\n"); at >= 0 {
				_, n := utf8.DecodeRuneInString(text[at:])
				end = at + n
			}
		}
		part := text[:end]
		text = text[end:]
		if strings.TrimSpace(part) == "" {
			continue
		}
		var count int64
		count, err = synthesize(part)
		characters += count
		if err != nil {
			break
		}
	}
	return errors.Join(err, charge.Finish(ctx, characters, err))
}

func (s *Service) Synthesize(ctx context.Context, account, conversation, voice, text string) (string, error) {
	return s.synthesize(ctx, account, conversation, "", voice, text)
}

func (s *SpeechSession) speechMessage(ctx context.Context, conversationID, messageID string) (*ent.Message, error) {
	if chats.IsQuestionMessageID(messageID) {
		return chats.ReadQuestionMessage(ctx, s.service.DB.Client, s.account, conversationID, messageID)
	}
	return s.service.DB.Message.Query().Where(
		message.KeyEQ(messageID), message.ConversationIDEQ(conversationID), message.RoleEQ("assistant"),
		message.HasConversationWith(conversation.AccountIDEQ(s.account)),
	).Select(message.FieldRole, message.FieldBody, message.FieldPlanProposal, message.FieldAttachment, message.FieldDeliveryState).Only(ctx)
}

// StreamMessageSpeech relays audio for a saved assistant message without creating a file.
func (s *SpeechSession) StreamMessageSpeech(ctx context.Context, conversationID, messageID, voice string, emit func(sampleRate int, pcm []byte, waitForCompletion bool) error) error {
	if conversationID == "" || messageID == "" {
		return host.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.channel.EffectiveLimits().SpeechTimeout)
	defer cancel()
	row, err := s.speechMessage(ctx, conversationID, messageID)
	if err != nil {
		return err
	}
	text := MessageSpeechText(row)
	if text == "" {
		return host.ErrInvalid
	}
	voice = s.SelectedAlias(voice)
	var rate int
	return s.Generate(ctx, voice, text, func(part string) (int64, error) {
		return s.StreamPlayback(ctx, voice, part, func(sampleRate int, pcm []byte, buffered bool) error {
			if rate != 0 && sampleRate != rate {
				return tts.ErrUnavailable
			}
			rate = sampleRate
			if emit == nil {
				return nil
			}
			return emit(rate, pcm, buffered && len(text) <= s.segmentBytes)
		})
	})
}

// MessageSpeechText returns the assistant's readable text without embedded cards.
func MessageSpeechText(row *ent.Message) string {
	if row.Role != "assistant" || len(row.Attachment) != 0 {
		return ""
	}
	text := row.Body
	if row.PlanProposal {
		if proposal, ok := chats.ParseProposal(text); ok {
			text = proposal.Markdown
		}
	} else if row.DeliveryState == "" && (strings.Contains(text, "```") || strings.Contains(text, "~~~")) {
		// Resident clara__message__send deliveries display literal text, including fences.
		var fence chats.MarkdownFence
		var spoken strings.Builder
		for raw := range strings.Lines(text) {
			language := fence.Read(chats.MarkdownLine(raw)).Language
			if !strings.EqualFold(language, "clara-html") && !strings.EqualFold(language, "clara-ui") {
				spoken.WriteString(raw)
			}
		}
		text = spoken.String()
	}
	text = strings.TrimSpace(speechAttachmentLink.ReplaceAllString(text, ""))
	if !utf8.ValidString(text) {
		return ""
	}
	return text
}

func (s *Service) synthesize(ctx context.Context, account, conversation, turn, voice, text string) (string, error) {
	if conversation == "" || strings.TrimSpace(text) == "" || !utf8.ValidString(text) {
		return "", host.ErrInvalid
	}
	if _, err := runevents.OwnedConversation(ctx, s.DB.Client, account, conversation); err != nil {
		return "", err
	}
	session, err := s.SpeechSession(ctx, account)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(transferidle.WithOwner(ctx), session.channel.EffectiveLimits().SpeechTimeout)
	defer cancel()
	wav, err := s.synthesizeWAV(ctx, session, account, voice, text)
	if err != nil {
		return "", err
	}
	file, err := s.Blobs.CreateChatOutput(ctx, account, conversation, "voice.wav", wav, func(tx *ent.Tx, _ blob.ChatFile) error {
		if _, err := runevents.LockOwnedConversation(ctx, s.DB, tx, account, conversation); err != nil {
			return err
		}
		if turn == "" {
			return nil
		}
		return imagetools.EnsureFileSendRunning(ctx, tx, conversation, turn)
	})
	return file.Path, err
}

func (s *Service) SynthesizeWAV(ctx context.Context, account, voice, text string) ([]byte, error) {
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) {
		return nil, host.ErrInvalid
	}
	session, err := s.SpeechSession(ctx, account)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, session.channel.EffectiveLimits().SpeechTimeout)
	defer cancel()
	return s.synthesizeWAV(ctx, session, account, voice, text)
}

func (s *Service) synthesizeWAV(ctx context.Context, session *SpeechSession, account, voice, text string) ([]byte, error) {
	if voice == "" {
		owner, err := s.DB.AccountProfile(ctx, account)
		if err != nil {
			return nil, err
		}
		voice = session.SelectedAlias(owner.SpeechVoice)
	}
	var pcm bytes.Buffer
	fileLimit := s.Blobs.FileLimit("audio")
	var sampleRate int
	write := func(rate int, chunk []byte) error {
		if sampleRate != 0 && sampleRate != rate {
			return tts.ErrUnavailable
		}
		sampleRate = rate
		if int64(pcm.Len())+int64(len(chunk))+audio.WAVHeaderBytes > fileLimit {
			return errors.New("synthesized audio exceeds file limit")
		}
		_, err := pcm.Write(chunk)
		return err
	}
	err := session.Generate(ctx, voice, text, func(part string) (int64, error) {
		return session.StreamPCM(ctx, voice, part, write)
	})
	if err != nil {
		return nil, err
	}
	wav, err := audio.EncodeWAV(pcm.Bytes(), sampleRate)
	if err != nil {
		return nil, err
	}
	return wav, nil
}

func (s *Service) SpeechTool(j turnstate.Job, channel toolchannel.Channel) tool.Tool {
	limits := channel.EffectiveLimits()
	voices := channel.Voice.Voices
	aliases := make([]string, len(voices))
	for i, voice := range voices {
		aliases[i] = voice.Alias
	}
	description := prompts.MustRender("tool-clara__speech__generate", struct {
		Voices      string
		SpeechBytes int
	}{strings.Join(aliases, ", "), limits.SpeechBytes})
	return tool.ManagedTimeout(tool.Func(tool.Definition{Name: media.SpeechName, OutputSchema: tool.TextSchema(), Description: description, Effects: []tool.Effect{tool.EffectNetwork}, Timeout: limits.SpeechTimeout},
		func(ctx context.Context, in media.SpeechInput) (tool.Result, error) {
			if strings.TrimSpace(in.Text) == "" {
				return tool.ErrorResult("text must contain speech to synthesize."), nil
			}
			name, err := s.synthesize(ctx, j.Account, j.Conversation, j.Turn, in.Voice, in.Text)
			return tool.TextResult((agentfs.Target{Scheme: "local", Path: name}).String()), err
		}))
}
