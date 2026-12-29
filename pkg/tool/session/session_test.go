package session

import (
	"context"
	"testing"

	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestSessionSendUsesRoleSchemaBeforeDispatch(t *testing.T) {
	for _, tc := range []struct {
		role     Role
		input    string
		accepted bool
	}{
		{Code, `{"id":"s","turn_id":"t","user_input":{"a":"yes"}}`, true},
		{Code, `{"id":"s","turn_id":"t","question_sequence":4,"user_input":{"a":"yes"}}`, false},
		{Ordinary, `{"id":"s","turn_id":"t","question_sequence":4,"user_input":{"a":"yes"}}`, true},
		{Ordinary, `{"id":"s","plan_action":"approve","message_id":"m"}`, true},
		{Ordinary, `{"id":"s","plan_action":"revise","message_id":"m"}`, false},
		{Ordinary, `{"id":"s","text":"follow","mode":"steer","queue_action":"clear","queue_version":4}`, false},
		{Personal, `{"id":"s","text":"follow","mode":"steer","queue_action":"clear"}`, false},
		{Personal, `{"id":"s","text":"follow","mode":"steer","queue_action":"clear","queue_version":4}`, true},
	} {
		var called bool
		items := Tools(tc.role, func(ctx context.Context, op string, input Input, request string) (any, error) {
			called = true
			if op != "send" || input.ID != "s" || request != "call" {
				t.Fatalf("unexpected dispatch %s %s %s", op, input.ID, request)
			}
			return "sent", nil
		})
		var send tool.Tool
		for _, item := range items {
			if item.Info().Name == "clara__session__send" {
				send = item
				break
			}
		}
		if send == nil {
			t.Fatal("missing session send operation")
		}
		result, err := send.Run(t.Context(), model.ToolCall{ID: "call", Input: tc.input})
		if called != tc.accepted || err != nil || result.IsError == tc.accepted || called && result.Content != `{"status":"sent"}` {
			t.Errorf("role=%d input=%s dispatched=%t result=%q err=%v", tc.role, tc.input, called, result.Content, err)
		}
	}
}
