package execution_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/contextoperation"
	"clara/internal/selected/agent/cloud/agenttest"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/model"
)

func TestRunContextOperationQueuesFollowups(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tool     bool
		fails    bool
		stops    bool
		overflow bool
	}{
		{name: "automatic compression"},
		{name: "automatic compression retries", overflow: true},
		{name: "automatic compression stopped", stops: true},
		{name: "tool compression", tool: true},
		{name: "tool compression failure", tool: true, fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := agenttest.New(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, err := s.Conversations.Create(ctx, "one", "context", false)
			if err != nil {
				t.Fatal(err)
			}
			oldInput := "old input marker"
			if !tc.tool {
				oldInput += strings.Repeat(" old details", 10000)
			}
			oldHistory := []model.Message{model.NewUserMessage(oldInput)}
			if tc.overflow {
				oldHistory = append(oldHistory, model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "old answer"}}})
			}
			history, err := json.Marshal(oldHistory)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(history).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			modelFixture := &agenttest.GatedContextSummary{Entered: make(chan struct{}), Release: make(chan struct{}), Fail: tc.fails, Overflow: tc.overflow}
			if tc.tool {
				modelFixture.Reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
					if step != 1 {
						return modelFixture.Fixture.Stream(ctx, call)
					}
					return func(yield func(model.StreamPart) bool) {
						if yield(agenttest.FixtureToolCall("compress", "clara__context__compress", "{}")) {
							yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls})
						}
					}, nil
				}
			}
			s.Model = modelFixture
			agenttest.SubmitTest(t, s, c.ID, "current input", "steer")
			j := agenttest.NextJob(t, s, c.ID)
			run, cancelRun, ok := s.Scheduler.Acquire(ctx, j.Identity)
			if !ok {
				t.Fatal("could not acquire run")
			}
			done := make(chan error, 1)
			go func() {
				err := s.Execution.Run(run, j)
				s.Scheduler.Release(j.Identity, cancelRun)
				done <- err
			}()
			select {
			case <-modelFixture.Entered:
			case err := <-done:
				t.Fatalf("run finished before compression: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("compression did not start")
			}
			operation, err := s.DB.ContextOperation.Query().Where(contextoperation.TurnIDEQ(j.Turn)).Only(ctx)
			if err != nil || operation.Action != contextoperation.ActionCompress || operation.State != contextoperation.StateRunning {
				t.Fatalf("compression did not publish activity: %v %v", operation, err)
			}
			queued := agenttest.SubmitTest(t, s, c.ID, "queued during compression", "steer")
			if queued.Status != "queued" || queued.TurnID != "" {
				t.Fatalf("follow-up bypassed the queue: %+v", queued)
			}
			queue := agenttest.QueueTest(t, s, c.ID)
			if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "steer", queue.Version); !errors.Is(err, host.ErrBusy) {
				t.Fatalf("queue steering was allowed during compression: %v", err)
			}
			wantState, wantHistory := "completed", "compressed handoff"
			if tc.stops {
				if err := s.Conversations.Stop(ctx, "one", c.ID, false, j.Turn); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-done:
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("stopped run returned %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("stopped compression kept running")
				}
				wantState, wantHistory = "stopped", "old input marker"
			} else {
				close(modelFixture.Release)
				agenttest.FinishedRun(t, done)
				if tc.fails {
					wantState, wantHistory = "failed", "old input marker"
				}
			}
			operation, err = s.DB.ContextOperation.Get(ctx, operation.ID)
			if err != nil || string(operation.State) != wantState {
				t.Fatalf("compression state: %v %v", operation, err)
			}
			if tc.overflow {
				count, err := s.DB.ContextOperation.Query().Where(contextoperation.TurnIDEQ(j.Turn)).Count(ctx)
				if count != 1 || modelFixture.Attempts != 2 || err != nil {
					t.Fatalf("compaction used %d operations and %d attempts: %v", count, modelFixture.Attempts, err)
				}
			}
			working, err := chatlog.WorkingContext(ctx, s.DB.Client, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			history = working.History
			agenttest.RequirePromptText(t, string(history), wantHistory, "current input")
			if strings.Contains(string(history), "queued during compression") {
				t.Fatal("queued input steered the current run")
			}
			if tc.stops {
				queue = agenttest.QueueTest(t, s, c.ID)
				if !queue.Paused || len(queue.Messages) != 0 || len(queue.Returned) != 1 || queue.Returned[0] != queued.MessageID {
					t.Fatalf("stop did not return the pending input: %+v", queue)
				}
				return
			}
			if err := s.Conversations.PromoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			if next := agenttest.NextJob(t, s, c.ID); next.Turn == j.Turn {
				t.Fatal("queued follow-up did not get a new run")
			}
		})
	}
}
