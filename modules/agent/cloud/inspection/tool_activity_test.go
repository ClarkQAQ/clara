package inspection_test

import (
	"context"
	"errors"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/activity"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

func TestStoppedAndFailedTurnsKeepToolDetails(t *testing.T) {
	ctx := context.Background()
	s := agenttest.New(t)
	for _, terminal := range []string{"stopped", "failed"} {
		t.Run(terminal, func(t *testing.T) {
			chat, err := s.Conversations.Create(ctx, "one", terminal, false)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := s.Conversations.Send(ctx, "one", chat.ID, "\u6267\u884c", "", "", "user")
			if err != nil {
				t.Fatal(err)
			}
			j := turnstate.Job{Identity: turnstate.Identity{Turn: turn, Conversation: chat.ID, Account: "one", Kind: "ordinary"}}
			state, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			const input = `{"command":"exit 1"}`
			call, err := s.Activity.RecordToolCall(ctx, j, model.ToolCallContent{ToolName: "shell", Input: input})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				return activity.RecordToolResult(ctx, s.DB, tx, j, call, model.ToolResultContent{
					Result: model.ToolResultOutputContentError{Error: errors.New("\u547d\u4ee4\u51fa\u9519")},
				})
			}); err != nil {
				t.Fatal(err)
			}
			if terminal == "stopped" {
				err = s.Conversations.Stop(ctx, "one", chat.ID, false)
			} else {
				err = s.Execution.Finish(ctx, j, state, "failed", "\u6267\u884c\u5931\u8d25")
			}
			if err != nil {
				t.Fatal(err)
			}
			current, err := s.DB.Run.Get(ctx, turn)
			if err != nil {
				t.Fatal(err)
			}
			started, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("state"),
				event.BodyEQ("running")).Only(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if string(current.State) != terminal || started.CreatedAt <= 0 || current.FinishedAt < started.CreatedAt {
				t.Fatalf("unexpected terminal time: %q [%d, %d]", current.State, started.CreatedAt, current.FinishedAt)
			}
			args, result, err := s.Inspection.ToolCallDetails(ctx, "one", chat.ID, call)
			if err != nil || args.Category != "shell" || args.Label != "exit 1" || args.Detail != input || result.Status != "failed" || result.Detail != "\u547d\u4ee4\u51fa\u9519" {
				t.Fatalf("unexpected tool details: %+v %+v %v", args, result, err)
			}
		})
	}
}
