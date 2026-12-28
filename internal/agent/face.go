package agent

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/run"
	"clara/internal/agent/prompts"
	store "clara/internal/store/cloud"
	"clara/pkg/tool"
)

const (
	faceExpressionToolName  = "face_expression"
	FaceExpressionEventKind = "face.expression"
	claraFaceAvatar         = "preset:clara/face"
	faceExpressionDuration  = 4 * time.Second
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

func (s *Service) faceExpressionTool(j job) tool.Tool {
	return tool.Func(tool.Definition{
		Name: faceExpressionToolName, OutputSchema: tool.ResultSchema[faceExpressionReceipt](),
		Description: prompts.MustRender("tool-face_expression", nil),
		InputSchema: faceExpressionSchema,
		Effects:     []tool.Effect{tool.EffectInteraction},
	}, func(ctx context.Context, input struct {
		Expression string `json:"expression"`
	}) (tool.Result, error) {
		var event faceExpressionEvent
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			chat, err := lockOwnedConversation(ctx, s.DB, tx, j.account, j.conversation)
			if err != nil {
				return err
			}
			if chat.Kind != conversation.KindClara {
				return ErrInvalid
			}
			if _, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), run.StateEQ(run.StateRunning)).OnlyID(ctx); err != nil {
				return err
			}
			event = faceExpressionEvent{Expression: input.Expression, ExpiresAt: now() + faceExpressionDuration.Milliseconds()}
			body, err := json.Marshal(event)
			if err != nil {
				return err
			}
			_, err = s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
				ConversationID: j.conversation, TurnID: j.turn,
				Kind: FaceExpressionEventKind, Body: string(body), CreatedAt: now(),
			})
			return err
		})
		if err != nil {
			return tool.Result{}, err
		}
		return resultJSON(faceExpressionReceipt{Status: "emitted", faceExpressionEvent: event})
	})
}
