package agent

import (
	"context"
	"fmt"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/run"
	"clara/pkg/model"
)

func TestContextUsageLatestFinishedRun(t *testing.T) {
	for _, clara := range []bool{false, true} {
		t.Run(fmt.Sprintf("clara=%t", clara), func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			chat, err := s.Create(ctx, "one", "\u7528\u91cf", clara)
			if err != nil {
				t.Fatal(err)
			}
			read := func() *ContextUsage {
				t.Helper()
				usage, err := readLatestContextUsage(ctx, s.DB.Client, chat.ID)
				if err != nil {
					t.Fatal(err)
				}
				return usage
			}
			if got := read(); got != nil {
				t.Fatalf("empty conversation has usage: %+v", got)
			}
			if clara {
				if _, err := s.Clara.Enqueue(ctx, "one", chat.ID, "tick", "current context", "context-test"); err != nil {
					t.Fatal(err)
				}
			} else {
				submitTest(t, s, chat.ID, "current context", "steer")
			}
			j := nextJob(t, s, chat.ID)
			s.Model = &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if got := read(); got != nil {
					t.Fatalf("running model has finished usage: %+v", got)
				}
				switch step {
				case 1:
					return residentPartsStream(
						model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "cwd", ToolCallName: "pwd", ToolCallInput: "{}"},
						model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls, Usage: model.Usage{InputTokens: 10, OutputTokens: 2, TotalTokens: 17, CacheReadTokens: 5, CacheReadReported: true}},
					), nil
				case 2:
					return residentPartsStream(
						model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "cwd-again", ToolCallName: "pwd", ToolCallInput: "{}"},
						model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls, Usage: model.Usage{InputTokens: 5, OutputTokens: 1, CacheReadReported: true}},
					), nil
				case 3:
					return residentTextStream("finished"), nil
				default:
					return nil, fmt.Errorf("unexpected model step %d", step)
				}
			}}
			if clara {
				err = s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply)
			} else {
				err = s.run(ctx, j)
			}
			if err != nil {
				t.Fatal(err)
			}
			got := read()
			if got == nil || got.RunID != j.turn || got.State != "completed" || got.FinishedAt <= 0 ||
				got.Calls != 3 || got.ReportedCalls != 2 || got.InputTokens != 20 || got.OutputTokens != 3 ||
				got.TotalTokens != 23 || got.CacheReadTokens != 5 || got.CacheReportedCalls != 2 {
				t.Fatalf("observed usage = %+v", got)
			}
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				chat, err := s.DB.LockConversation(ctx, tx, chat.ID)
				if err != nil {
					return err
				}
				sequence, err := nextRunSequence(ctx, tx, chat)
				if err != nil {
					return err
				}
				return tx.Run.Create().SetID("legacy").SetConversationID(chat.ID).SetKind(run.Kind(chat.Kind)).
					SetSequence(sequence).SetState(run.StateQueued).SetStartedAt(got.FinishedAt + 1).Exec(ctx)
			}); err != nil {
				t.Fatal(err)
			}
			if latest := read(); latest == nil || *latest != *got {
				t.Fatalf("queued run hid prior usage: %+v", latest)
			}
			if err := s.DB.Client.Run.UpdateOneID("legacy").SetState(run.StateCompleted).SetFinishedAt(got.FinishedAt + 2).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if latest := read(); latest == nil || latest.RunID != "legacy" || latest.Calls != 0 || latest.ReportedCalls != 0 {
				t.Fatalf("legacy run inherited other usage: %+v", latest)
			}
			if clara {
				_, err = s.ControlClara(ctx, "one", chat.ID, "reset")
			} else {
				err = s.Delete(ctx, "one", chat.ID, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			if latest := read(); latest != nil {
				t.Fatalf("deleted context retained usage: %+v", latest)
			}
			countTest(t, 0, s.DB.AgentContextRunUsage.Query())
		})
	}
}
