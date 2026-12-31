package execution

import (
	"context"
	"strings"

	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

func (r *Service) StreamResident(ctx context.Context, j turnstate.Job, state *checkpoint.State, language model.LanguageModel) error {
	return r.streamConversation(ctx, j, state, language, roles.ResidentRole)
}

type ReplyReminderPrompt struct {
	MessageID string
	ChannelID string
}

func (r *Service) CheckReply(ctx context.Context, j turnstate.Job, state *checkpoint.State) error {
	if prompted, err := r.Messages.RemindReviews(ctx, j, state); err != nil || prompted {
		return err
	}
	if strings.TrimSpace(state.Final) == "" {
		return nil
	}
	input, err := r.Messages.LatestReplyInput(ctx, j)
	if err != nil || input == nil {
		return err
	}
	sent, err := r.Messages.ReplyAccepted(ctx, j, state, input)
	if err != nil {
		return err
	}
	if sent {
		return nil
	}
	if state.ReplyReminderFor == input.ID {
		state.Complete = false
		return chats.ErrMessageNotSent
	}
	text, err := prompts.Render("reply-reminder", ReplyReminderPrompt{MessageID: chatlog.MessageReference(input), ChannelID: chatlog.ModelChannelReference(input.ChannelID)})
	if err != nil {
		return err
	}
	state.Complete = false
	state.ReplyReminderFor = input.ID
	reminder := model.NewUserMessage(text)
	reminder.Metadata = &model.MessageMetadata{Kind: "reply_reminder", TurnID: j.Turn}
	state.AppendPendingInputs(reminder)
	return nil
}
