package subagent_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/pkg/model"
)

func TestStopWaitsForResearchTaskAlreadyClosing(t *testing.T) {
	t.Parallel()
	s := agenttest.New(t)
	ctx, timeout := context.WithTimeout(t.Context(), 20*time.Second)
	defer timeout()
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "ask the researcher", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	work, cancel, ok := s.Scheduler.Acquire(ctx, j.Identity)
	if !ok {
		t.Fatal("acquire")
	}
	defer cancel()
	childStarted, childCanceled, childExit := make(chan struct{}), make(chan struct{}), make(chan struct{})
	releaseChild := sync.OnceFunc(func() { close(childExit) })
	defer releaseChild()
	s.Model = &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, call model.Call, _ int) (model.StreamResponse, error) {
		if strings.Contains(agenttest.PromptLayerText(call, model.MessageRoleUser), "controlled child investigation") {
			close(childStarted)
			<-ctx.Done()
			close(childCanceled)
			<-childExit
			return nil, ctx.Err()
		}
		if len(agenttest.QuestionTestResults(call)) == 0 {
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("launch", "clara__subagent__spawn", `{"name":"controlled_child","role":"researcher","task":"controlled child investigation"}`),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-childStarted:
			return agenttest.CalendarFixtureCall("clara__subagent__close", `{"target":"controlled_child"}`), nil
		}
	}}
	done := make(chan error, 1)
	go func() {
		err := s.Execution.Run(work, j)
		s.Scheduler.Release(j.Identity, cancel)
		done <- err
	}()
	select {
	case <-childCanceled:
	case err := <-done:
		t.Fatalf("parent returned before the child began closing: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, j.Turn); err != nil {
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
	stopping, err := s.DB.Run.Get(ctx, j.Turn)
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
	stopped, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || stopped.State != run.StateStopped {
		t.Fatalf("terminal state after the child returned: %v, %v", stopped, err)
	}
}
