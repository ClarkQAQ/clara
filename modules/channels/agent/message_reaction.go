package messaging

import (
	"context"
	"encoding/json"
	"errors"

	ent "clara/ent/cloud"
	"clara/ent/cloud/claramessagereaction"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompts"
	turnstate "clara/internal/selected/chat/cloud/turn"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/emoji"
)

const MessageReactionTool = "clara__message__react"

type messageReactionEvent struct {
	MessageID  string `json:"messageId"`
	UserEmoji  string `json:"userEmoji"`
	ClaraEmoji string `json:"claraEmoji"`
}

type MessageReactionInput struct {
	MessageID string  `json:"message_id"`
	Emoji     *string `json:"emoji"`
}

type MessageReactionReceipt struct {
	MessageID string `json:"message_id"`
	Emoji     string `json:"emoji"`
}

func canonicalReaction(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if canonical, ok := emoji.Canonical(value); ok {
		return canonical, nil
	}
	return "", host.ErrInvalid
}

type MessageReaction struct {
	MessageID, UserEmoji, ClaraEmoji string
	Version                          int64
}

func (r *Service) React(ctx context.Context, account, conversation, messageID, value string) (MessageReaction, error) {
	var state MessageReaction
	canonical, err := canonicalReaction(value)
	if err != nil {
		return state, err
	}
	if messageID == "" {
		return state, host.ErrInvalid
	}
	err = r.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := runevents.LockOwnedConversation(ctx, r.DB, tx, account, conversation); err != nil {
			return err
		}
		if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		state, err = r.setMessageReaction(ctx, tx, account, conversation, "", messageID, canonical)
		return err
	})
	return state, err
}

func (r *Service) setMessageReaction(ctx context.Context, tx *ent.Tx, account, conversation, run, messageID, value string) (MessageReaction, error) {
	if _, err := tx.ResidentAgent.Query().Where(residentagent.AccountIDEQ(account), residentagent.ConversationIDEQ(conversation)).OnlyID(ctx); err != nil {
		return MessageReaction{}, err
	}
	target, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.KeyEQ(messageID),
		message.ChannelIDEQ("web"), message.RoleIn("user", "assistant")).OnlyID(ctx)
	if err != nil {
		return MessageReaction{}, err
	}
	state := MessageReaction{MessageID: messageID}
	previous, err := tx.ClaraMessageReaction.Query().Where(claramessagereaction.MessageIDEQ(target)).Only(ctx)
	if err == nil {
		state.UserEmoji, state.ClaraEmoji, state.Version = previous.UserEmoji, previous.ClaraEmoji, previous.Version
	} else if !ent.IsNotFound(err) {
		return state, err
	}
	selected := &state.UserEmoji
	if run != "" {
		selected = &state.ClaraEmoji
	}
	if *selected == value {
		return state, nil
	}
	*selected = value
	body, err := json.Marshal(messageReactionEvent{
		MessageID: messageID, UserEmoji: state.UserEmoji, ClaraEmoji: state.ClaraEmoji,
	})
	if err != nil {
		return state, err
	}
	event, err := r.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: conversation, TurnID: run, Kind: "message.reaction", Body: string(body), CreatedAt: host.Now(),
	})
	if err != nil {
		return state, err
	}
	state.Version = event.ID
	err = tx.ClaraMessageReaction.Create().SetMessageID(target).SetUserEmoji(state.UserEmoji).
		SetClaraEmoji(state.ClaraEmoji).SetVersion(state.Version).
		OnConflictColumns(claramessagereaction.FieldMessageID).UpdateNewValues().Exec(ctx)
	if err == nil {
		store.MarkChangeAfterCommit(ctx, tx)
	}
	return state, err
}

func (r *Service) ReactionTool(j turnstate.Job) tool.Tool {
	return tool.FuncWithCall(tool.Definition{
		Name: MessageReactionTool, OutputSchema: tool.ResultSchema[MessageReactionReceipt](), Description: prompts.MustRender("message-reaction-tool", nil),
		InputSchema: json.RawMessage(`{"type":"object","properties":{"message_id":{"type":"string"},"emoji":{"type":"string"}},"required":["message_id","emoji"],"additionalProperties":false}`),
		Effects:     []tool.Effect{tool.EffectInteraction},
	}, func(ctx context.Context, input MessageReactionInput, call model.ToolCall) (tool.Result, error) {
		if input.Emoji == nil || input.MessageID == "" || call.ID == "" {
			return tool.ErrorResult("message_id and emoji are required"), nil
		}
		canonical, err := canonicalReaction(*input.Emoji)
		if err != nil {
			return tool.ErrorResult("Use one valid emoji"), nil
		}
		receipt := MessageReactionReceipt{MessageID: input.MessageID, Emoji: canonical}
		err = r.DB.Write(ctx, func(tx *ent.Tx) error {
			if err := r.lockResidentEffect(ctx, tx, j.Account, j.Conversation, j.Turn); err != nil {
				return err
			}
			target, err := tx.Message.Query().Where(message.ConversationIDEQ(j.Conversation), chatlog.MessageReferenceFilter(input.MessageID),
				message.ChannelIDEQ("web"), message.RoleIn("user", "assistant")).Only(ctx)
			if err != nil {
				return err
			}
			receipt.MessageID = target.Key
			input.MessageID = chatlog.MessageReference(target)
			saved, err := ReadMessageReactionCall(ctx, tx.Client(), j.Turn, call.ID)
			if err == nil {
				if saved.MessageID != receipt.MessageID || saved.Emoji != receipt.Emoji {
					return host.ErrInvalid
				}
				return nil
			}
			if !ent.IsNotFound(err) {
				return err
			}
			if _, err := r.setMessageReaction(ctx, tx, j.Account, j.Conversation, j.Turn, receipt.MessageID, receipt.Emoji); err != nil {
				return err
			}
			return tx.ClaraMessageReactionCall.Create().SetRunID(j.Turn).SetCallID(call.ID).
				SetMessageID(receipt.MessageID).SetEmoji(receipt.Emoji).Exec(ctx)
		})
		switch {
		case ent.IsNotFound(err):
			return tool.ErrorResult("This message does not support reactions"), nil
		case errors.Is(err, host.ErrInvalid):
			return tool.ErrorResult("This call already used different arguments"), nil
		case err != nil:
			return tool.Result{}, err
		}
		receipt.MessageID = input.MessageID
		return tool.JSONResult(receipt)
	})
}
