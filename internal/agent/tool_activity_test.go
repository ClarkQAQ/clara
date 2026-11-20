package agent

import (
	"context"
	"errors"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/event"
	"clara-code/pkg/model"
)

func TestStoppedAndFailedTurnsKeepToolDetails(t *testing.T) {
	ctx := context.Background()
	s := testService(t)
	for _, terminal := range []string{"stopped", "failed"} {
		t.Run(terminal, func(t *testing.T) {
			chat, err := s.Create(ctx, "one", terminal, false)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := s.Send(ctx, "one", chat.ID, "执行", "", "", "user")
			if err != nil {
				t.Fatal(err)
			}
			j := job{turn: turn, conversation: chat.ID, account: "one", kind: "ordinary"}
			state, err := s.begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			const input = `{"cmd":"exit 1"}`
			call, err := s.recordToolCall(ctx, j, model.ToolCallContent{ToolName: "exec_command", Input: input}, false)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				return recordToolResult(ctx, s.DB, tx, j, call, model.ToolResultContent{
					Result: model.ToolResultOutputContentError{Error: errors.New("命令出错")},
				})
			}); err != nil {
				t.Fatal(err)
			}
			if terminal == "stopped" {
				err = s.Stop(ctx, "one", chat.ID, false)
			} else {
				err = s.finish(ctx, j, state, "failed", "执行失败")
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
			args, result, err := s.ToolCallDetails(ctx, "one", chat.ID, call)
			if err != nil || args.Detail != input || result.Status != "failed" || result.Detail != "命令出错" {
				t.Fatalf("unexpected tool details: %+v %+v %v", args, result, err)
			}
		})
	}
}
