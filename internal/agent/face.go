package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/tool"
)

const (
	faceExpressionToolName  = "face_expression"
	FaceExpressionEventKind = "face.expression"
	claraFaceAvatar         = "preset:clara/face"
	faceExpressionDuration  = 4 * time.Second
)

var faceExpressions = []string{"gentle", "happy", "shy", "surprised", "wink", "concerned", "love", "affirm", "curious", "refuse"}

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

func ActiveFaceExpressionEvent(body string, at int64) bool {
	var event faceExpressionEvent
	return json.Unmarshal([]byte(body), &event) == nil &&
		slices.Contains(faceExpressions, event.Expression) && event.ExpiresAt > at
}

func (s *Service) faceExpressionTool(j job) tool.Tool {
	return tool.Func(tool.Definition{
		Name:        faceExpressionToolName,
		Description: prompts.MustRender("tool-face_expression", nil),
		InputSchema: faceExpressionSchema,
		Effects:     []tool.Effect{tool.EffectInteraction},
	}, func(ctx context.Context, input struct {
		Expression string `json:"expression"`
	}) (tool.Result, error) {
		var event faceExpressionEvent
		err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
			if _, err := query.New(tx).AgentFaceRunAuthorized(ctx, query.AgentFaceRunAuthorizedParams{
				RunID: j.turn, ConversationID: j.conversation, AccountID: j.account,
			}); err != nil {
				return err
			}
			event = faceExpressionEvent{Expression: input.Expression, ExpiresAt: now() + faceExpressionDuration.Milliseconds()}
			body, err := json.Marshal(event)
			if err != nil {
				return err
			}
			return insertEvent(ctx, tx, j.conversation, j.turn, FaceExpressionEventKind, string(body))
		})
		if err != nil {
			return tool.Result{}, err
		}
		return resultJSON(struct {
			Status string `json:"status"`
			faceExpressionEvent
		}{Status: "emitted", faceExpressionEvent: event})
	})
}
