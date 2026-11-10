package agent

import (
	"context"
	"errors"
	"testing"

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
			call, err := s.recordToolCall(ctx, j, model.ToolCallContent{ToolName: "exec_command", Input: input})
			if err != nil {
				t.Fatal(err)
			}
			if err := recordToolResult(ctx, s.DB, j, call, model.ToolResultContent{
				Result: model.ToolResultOutputContentError{Error: errors.New("命令出错")},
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
			var status string
			var started, finished int64
			if err := s.DB.QueryRowContext(ctx, `SELECT t.state,t.finished_at,
		(SELECT created_at FROM events WHERE turn_id=t.id AND kind='state' AND body='running') FROM turns t WHERE id=?`,
				turn).Scan(&status, &finished, &started); err != nil || status != terminal || started <= 0 || finished < started {
				t.Fatalf("unexpected terminal time: %q [%d, %d] %v", status, started, finished, err)
			}
			args, result, err := s.ToolCallDetails(ctx, "one", chat.ID, call)
			if err != nil || args.Detail != input || result.Status != "failed" || result.Detail != "命令出错" {
				t.Fatalf("unexpected tool details: %+v %+v %v", args, result, err)
			}
		})
	}
}
