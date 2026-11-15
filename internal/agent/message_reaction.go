package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/emoji"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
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

func (r *ResidentRuntime) SetUserMessageReaction(ctx context.Context, account, conversation, messageID, value string) (query.ClaraMessageReaction, error) {
	var state query.ClaraMessageReaction
	canonical, err := canonicalReaction(value)
	if err != nil {
		return state, err
	}
	err = r.service.DB.Transaction(ctx, func(tx *sql.Tx) error {
		state, err = setMessageReaction(ctx, query.New(tx), account, conversation, "", messageID, canonical)
		return err
	})
	return state, err
}

func setMessageReaction(ctx context.Context, q *query.Queries, account, conversation, run, messageID, value string) (query.ClaraMessageReaction, error) {
	if messageID == "" {
		return query.ClaraMessageReaction{}, ErrInvalid
	}
	if _, err := q.ClaraMessageReactionTarget(ctx, query.ClaraMessageReactionTargetParams{
		AccountID: account, ConversationID: conversation, MessageID: messageID,
	}); err != nil {
		return query.ClaraMessageReaction{}, err
	}
	state, err := q.ClaraMessageReaction(ctx, messageID)
	if errors.Is(err, sql.ErrNoRows) {
		state.MessageID = messageID
	} else if err != nil {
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
	state.Version, err = q.InsertClaraMessageReactionEvent(ctx, query.InsertClaraMessageReactionEventParams{
		ConversationID: conversation, TurnID: run, Body: string(body), CreatedAt: now(),
	})
	if err != nil {
		return state, err
	}
	return state, q.UpsertClaraMessageReaction(ctx, query.UpsertClaraMessageReactionParams(state))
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
			return tool.ErrorResult("message_id 和 emoji 必填"), nil
		}
		canonical, err := canonicalReaction(*input.Emoji)
		if err != nil {
			return tool.ErrorResult("请使用一个有效的表情"), nil
		}
		receipt := messageReactionReceipt{MessageID: input.MessageID, Emoji: canonical}
		err = r.service.DB.Transaction(ctx, func(tx *sql.Tx) error {
			q := query.New(tx)
			if _, err := q.AgentResidentRunAuthorized(ctx, query.AgentResidentRunAuthorizedParams{
				RunID: j.turn, AgentID: j.conversation, AccountID: j.account,
			}); err != nil {
				return err
			}
			saved, err := q.ClaraMessageReactionCall(ctx, query.ClaraMessageReactionCallParams{RunID: j.turn, CallID: call.ID})
			if err == nil {
				if saved.MessageID != receipt.MessageID || saved.Emoji != receipt.Emoji {
					return ErrInvalid
				}
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := setMessageReaction(ctx, q, j.account, j.conversation, j.turn, receipt.MessageID, receipt.Emoji); err != nil {
				return err
			}
			return q.InsertClaraMessageReactionCall(ctx, query.InsertClaraMessageReactionCallParams{
				RunID: j.turn, CallID: call.ID, MessageID: receipt.MessageID, Emoji: receipt.Emoji,
			})
		})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return tool.ErrorResult("这条消息无法添加表情"), nil
		case errors.Is(err, ErrInvalid):
			return tool.ErrorResult("该调用已经使用其他参数"), nil
		case err != nil:
			return tool.Result{}, err
		}
		return resultJSON(receipt)
	}}
}
