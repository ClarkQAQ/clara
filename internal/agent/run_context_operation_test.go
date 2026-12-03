package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"clara/internal/db/ent/agentcontext"
	"clara/internal/db/ent/contextoperation"
	"clara/pkg/model"
)

type gatedContextSummary struct {
	capturedPromptModel
	entered  chan struct{}
	release  chan struct{}
	attempts int
	fail     bool
	overflow bool
}

func (*gatedContextSummary) ModelLimits() (int64, int64, []string) {
	return 32000, 100, []string{"text"}
}

func (m *gatedContextSummary) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	m.attempts++
	if !demoSummaryRequest(call) || m.attempts > 1 && !m.overflow || m.attempts > 2 {
		return nil, errors.New("unexpected generation request")
	}
	if m.attempts == 2 {
		return demoText("compressed handoff"), nil
	}
	close(m.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.release:
		if m.fail {
			return nil, errors.New("summary generation failed")
		}
		if m.overflow {
			return nil, &model.ProviderError{Message: "fixture context overflow", ContextTooLargeErr: true}
		}
		return demoText("compressed handoff"), nil
	}
}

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
			s := testService(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, err := s.Create(ctx, "one", "context", false)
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
			modelFixture := &gatedContextSummary{entered: make(chan struct{}), release: make(chan struct{}), fail: tc.fails, overflow: tc.overflow}
			if tc.tool {
				modelFixture.reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
					if step != 1 {
						return modelFixture.Demo.Stream(ctx, call)
					}
					return func(yield func(model.StreamPart) bool) {
						if yield(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "compress", ToolCallName: "compress_context", ToolCallInput: "{}"}) {
							yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls})
						}
					}, nil
				}
			}
			s.Model = modelFixture
			submitTest(t, s, c.ID, "current input", "steer")
			j := nextJob(t, s, c.ID)
			run, cancelRun, ok := s.acquire(ctx, j)
			if !ok {
				t.Fatal("could not acquire run")
			}
			done := make(chan error, 1)
			go func() {
				err := s.run(run, j)
				s.release(j, cancelRun)
				done <- err
			}()
			select {
			case <-modelFixture.entered:
			case err := <-done:
				t.Fatalf("run finished before compression: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("compression did not start")
			}
			operation, err := s.DB.ContextOperation.Query().Where(contextoperation.TurnIDEQ(j.turn)).Only(ctx)
			if err != nil || operation.Action != contextoperation.ActionCompress || operation.State != contextoperation.StateRunning {
				t.Fatalf("compression did not publish activity: %v %v", operation, err)
			}
			queued := submitTest(t, s, c.ID, "queued during compression", "steer")
			if queued.Status != "queued" || queued.TurnID != "" {
				t.Fatalf("follow-up bypassed the queue: %+v", queued)
			}
			queue := queueTest(t, s, c.ID)
			if _, err := s.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "steer", queue.Version); !errors.Is(err, ErrBusy) {
				t.Fatalf("queue steering was allowed during compression: %v", err)
			}
			wantState, wantHistory := "completed", "compressed handoff"
			if tc.stops {
				if err := s.Stop(ctx, "one", c.ID, false, j.turn); err != nil {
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
				close(modelFixture.release)
				finishedRun(t, done)
				if tc.fails {
					wantState, wantHistory = "failed", "old input marker"
				}
			}
			operation, err = s.DB.ContextOperation.Get(ctx, operation.ID)
			if err != nil || string(operation.State) != wantState {
				t.Fatalf("compression state: %v %v", operation, err)
			}
			if tc.overflow {
				count, err := s.DB.ContextOperation.Query().Where(contextoperation.TurnIDEQ(j.turn)).Count(ctx)
				if count != 1 || modelFixture.attempts != 2 || err != nil {
					t.Fatalf("compaction used %d operations and %d attempts: %v", count, modelFixture.attempts, err)
				}
			}
			working, err := workingContext(ctx, s.DB.Client, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			history = working.History
			requirePromptText(t, string(history), wantHistory, "current input")
			if strings.Contains(string(history), "queued during compression") {
				t.Fatal("queued input steered the current run")
			}
			if tc.stops {
				queue = queueTest(t, s, c.ID)
				if !queue.Paused || len(queue.Messages) != 1 || queue.Messages[0].ID != queued.MessageID {
					t.Fatalf("stop did not preserve the paused queue: %+v", queue)
				}
				return
			}
			if err := s.promoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			if next := nextJob(t, s, c.ID); next.turn == j.turn {
				t.Fatal("queued follow-up did not get a new run")
			}
		})
	}
}
