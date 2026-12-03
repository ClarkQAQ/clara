package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/db/ent/run"
	"clara/pkg/model"
)

func TestStopWaitsForResearchTaskAlreadyClosing(t *testing.T) {
	t.Parallel()
	s := testService(t)
	ctx, timeout := context.WithTimeout(t.Context(), 20*time.Second)
	defer timeout()
	chat, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "ask the researcher", "steer")
	j := nextJob(t, s, chat.ID)
	work, cancel, ok := s.acquire(ctx, j)
	if !ok {
		t.Fatal("acquire")
	}
	defer cancel()
	childStarted, childCanceled, childExit := make(chan struct{}), make(chan struct{}), make(chan struct{})
	releaseChild := sync.OnceFunc(func() { close(childExit) })
	defer releaseChild()
	s.Model = &capturedPromptModel{reply: func(ctx context.Context, call model.Call, _ int) (model.StreamResponse, error) {
		if strings.Contains(promptLayerText(call, model.MessageRoleUser), "controlled child investigation") {
			close(childStarted)
			<-ctx.Done()
			close(childCanceled)
			<-childExit
			return nil, ctx.Err()
		}
		if len(questionTestResults(call)) == 0 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "launch", ToolCallName: "spawn_agent",
					ToolCallInput: `{"task_name":"controlled_child","role":"researcher","message":"controlled child investigation"}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-childStarted:
			return residentTextStream("parent text completed"), nil
		}
	}}
	done := make(chan error, 1)
	go func() {
		err := s.run(work, j)
		s.release(j, cancel)
		done <- err
	}()
	select {
	case <-childCanceled:
	case err := <-done:
		t.Fatalf("parent returned before the child began closing: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := s.Stop(ctx, "one", chat.ID, false, j.turn); err != nil {
		t.Fatal(err)
	}
	normalCleanup := time.NewTimer(5200 * time.Millisecond)
	defer normalCleanup.Stop()
	select {
	case err := <-done:
		t.Fatalf("stop finished while the managed research task was still running: %v", err)
	case <-normalCleanup.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stopping, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil || stopping.State != run.StateStopping {
		t.Fatalf("turn did not remain stopping: %v, %v", stopping, err)
	}
	releaseChild()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("parent did not observe cancellation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stopped, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil || stopped.State != run.StateStopped {
		t.Fatalf("terminal state after the child returned: %v, %v", stopped, err)
	}
}
