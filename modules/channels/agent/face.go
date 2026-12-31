package messaging

import (
	"context"
	"encoding/json"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/run"
	msgcontract "clara/internal/selected/channels/agent/contract"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompts"
	turnstate "clara/internal/selected/chat/cloud/turn"
	store "clara/internal/store/cloud"
	"clara/pkg/tool"
)

var faceExpressions = []string{
	"gentle", "happy", "shy", "surprised", "wink", "concerned", "love", "affirm", "curious", "refuse",
	"laugh", "skeptical", "relieved", "sad",
}

var faceExpressionSchema = func() json.RawMessage {
	raw, _ := json.Marshal(map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"expression": map[string]any{"type": "string", "enum": faceExpressions}},
		"required":             []string{"expression"},
		"additionalProperties": false,
	})
	return raw
}()

type faceExpressionEvent struct {
	Expression string `json:"expression"`
	ExpiresAt  int64  `json:"expires_at"`
}

type faceExpressionReceipt struct {
	Status string `json:"status"`
	faceExpressionEvent
}

func ActiveFaceExpressionEvent(body string, at int64) bool {
	var event faceExpressionEvent
	return json.Unmarshal([]byte(body), &event) == nil &&
		slices.Contains(faceExpressions, event.Expression) && event.ExpiresAt > at
}

func (s *Service) FaceExpressionTool(j turnstate.Job) tool.Tool {
	return tool.Func(tool.Definition{
		Name: msgcontract.FaceExpressionToolName, OutputSchema: tool.ResultSchema[faceExpressionReceipt](),
		Description: prompts.MustRender("tool-clara__face__set_expression", nil),
		InputSchema: faceExpressionSchema,
		Effects:     []tool.Effect{tool.EffectInteraction},
	}, func(ctx context.Context, input struct {
		Expression string `json:"expression"`
	}) (tool.Result, error) {
		var event faceExpressionEvent
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			chat, err := runevents.LockOwnedConversation(ctx, s.DB, tx, j.Account, j.Conversation)
			if err != nil {
				return err
			}
			if chat.Kind != conversation.KindClara {
				return host.ErrInvalid
			}
			if _, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation), run.StateEQ(run.StateRunning)).OnlyID(ctx); err != nil {
				return err
			}
			event = faceExpressionEvent{Expression: input.Expression, ExpiresAt: host.Now() + msgcontract.FaceExpressionDuration.Milliseconds()}
			body, err := json.Marshal(event)
			if err != nil {
				return err
			}
			_, err = s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
				ConversationID: j.Conversation, TurnID: j.Turn,
				Kind: msgcontract.FaceExpressionEventKind, Body: string(body), CreatedAt: host.Now(),
			})
			return err
		})
		if err != nil {
			return tool.Result{}, err
		}
		return tool.JSONResult(faceExpressionReceipt{Status: "emitted", faceExpressionEvent: event})
	})
}
