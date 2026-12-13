package agent

import (
	"context"
	"encoding/json"
	"errors"

	"clara/internal/agent/prompts"
	"clara/internal/db/ent"
	"clara/internal/db/ent/claramessagereaction"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/entstore"
	"clara/internal/emoji"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const messageReactionTool = "message_react"

type messageReactionEvent struct {
	MessageID  string `json:"messageId"`
	UserEmoji  string `json:"userEmoji"`
	ClaraEmoji string `json:"claraEmoji"`
}

type messageReactionInput struct {
	MessageID string  `json:"message_id"`
	Emoji     *string `json:"emoji"`
}

type messageReactionReceipt struct {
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
	return "", ErrInvalid
}

type MessageReaction struct {
	MessageID, UserEmoji, ClaraEmoji string
	Version                          int64
}

func (r *ResidentRuntime) SetUserMessageReaction(ctx context.Context, account, conversation, messageID, value string) (MessageReaction, error) {
	var state MessageReaction
	canonical, err := canonicalReaction(value)
	if err != nil {
		return state, err
	}
	if messageID == "" {
		return state, ErrInvalid
	}
	err = r.service.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := lockOwnedConversation(ctx, r.service.DB, tx, account, conversation); err != nil {
			return err
		}
		if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		state, err = r.setMessageReaction(ctx, tx, account, conversation, "", messageID, canonical)
		return err
	})
	return state, err
}

func (r *ResidentRuntime) setMessageReaction(ctx context.Context, tx *ent.Tx, account, conversation, run, messageID, value string) (MessageReaction, error) {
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
	event, err := r.service.DB.AppendTimeline(ctx, tx, entstore.TimelineEvent{
		ConversationID: conversation, TurnID: run, Kind: "message.reaction", Body: string(body), CreatedAt: now(),
	})
	if err != nil {
		return state, err
	}
	state.Version = event.ID
	err = tx.ClaraMessageReaction.Create().SetMessageID(target).SetUserEmoji(state.UserEmoji).
		SetClaraEmoji(state.ClaraEmoji).SetVersion(state.Version).
		OnConflictColumns(claramessagereaction.FieldMessageID).UpdateNewValues().Exec(ctx)
	if err == nil {
		entstore.MarkChangeAfterCommit(ctx, tx)
	}
	return state, err
}

func (r *ResidentRuntime) reactionTool(j job) tool.Tool {
	base := tool.Func(tool.Definition{
		Name: messageReactionTool, Description: prompts.MustRender("message-reaction-tool", nil),
		InputSchema: json.RawMessage(`{"type":"object","properties":{"message_id":{"type":"string"},"emoji":{"type":"string"}},"required":["message_id","emoji"],"additionalProperties":false}`),
		Effects:     []tool.Effect{tool.EffectInteraction},
	}, func(context.Context, messageReactionInput) (tool.Result, error) { return tool.Result{}, nil })
	return callTool{Tool: base, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		var input messageReactionInput
		if err := json.Unmarshal([]byte(call.Input), &input); err != nil || input.Emoji == nil || input.MessageID == "" || call.ID == "" {
			return tool.ErrorResult("message_id and emoji are required"), nil
		}
		canonical, err := canonicalReaction(*input.Emoji)
		if err != nil {
			return tool.ErrorResult("Use one valid emoji"), nil
		}
		receipt := messageReactionReceipt{MessageID: input.MessageID, Emoji: canonical}
		err = r.service.DB.Write(ctx, func(tx *ent.Tx) error {
			if err := r.lockResidentEffect(ctx, tx, j.account, j.conversation, j.turn); err != nil {
				return err
			}
			target, err := tx.Message.Query().Where(message.ConversationIDEQ(j.conversation), messageReferenceFilter(input.MessageID),
				message.ChannelIDEQ("web"), message.RoleIn("user", "assistant")).Only(ctx)
			if err != nil {
				return err
			}
			receipt.MessageID = target.Key
			input.MessageID = messageReference(target)
			saved, err := readMessageReactionCall(ctx, tx.Client(), j.turn, call.ID)
			if err == nil {
				if saved.MessageID != receipt.MessageID || saved.Emoji != receipt.Emoji {
					return ErrInvalid
				}
				return nil
			}
			if !ent.IsNotFound(err) {
				return err
			}
			if _, err := r.setMessageReaction(ctx, tx, j.account, j.conversation, j.turn, receipt.MessageID, receipt.Emoji); err != nil {
				return err
			}
			return tx.ClaraMessageReactionCall.Create().SetRunID(j.turn).SetCallID(call.ID).
				SetMessageID(receipt.MessageID).SetEmoji(receipt.Emoji).Exec(ctx)
		})
		switch {
		case ent.IsNotFound(err):
			return tool.ErrorResult("This message does not support reactions"), nil
		case errors.Is(err, ErrInvalid):
			return tool.ErrorResult("This call already used different arguments"), nil
		case err != nil:
			return tool.Result{}, err
		}
		receipt.MessageID = input.MessageID
		return resultJSON(receipt)
	}}
}
