package terminal

import (
	"context"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

func TestQueueEditAndStopPrependToDraft(t *testing.T) {
	a := testApp(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready := make(chan struct{})
	run, err := a.conv.Session.Start(ctx, core.AgentStreamCall{
		Prompt: "first",
		PrepareStep: func(ctx context.Context, _ core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			close(ready)
			<-ctx.Done()
			return ctx, core.PrepareStepResult{}, ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := run.FollowUp(model.NewUserMessage("A")); err != nil {
		t.Fatal(err)
	}
	if err := run.Steer(model.NewUserMessage("B")); err != nil {
		t.Fatal(err)
	}
	a.editor.replace("draft")
	a.queueCommand("/queue", "")
	if a.picker == nil || len(a.picker.items) != 2 || len(a.view.history) != 0 {
		t.Fatal("pending items must stay out of the transcript")
	}
	a.handle(key{code: "down"})
	a.handle(key{code: "enter"})
	if rows := a.queueRows(); len(rows) != 1 || !strings.Contains(rows[0], "Follow-up queued #1") || a.editor.text != "B\ndraft" {
		t.Fatalf("rows %q draft %q", rows, a.editor.text)
	}
	run.Cancel()
	_, _ = run.Wait(ctx)
	a.restoreReturnedInputs()
	a.restoreReturnedInputs()
	if a.editor.text != "A\nB\ndraft" || len(a.queueRows()) != 0 {
		t.Fatalf("rows %q draft %q", a.queueRows(), a.editor.text)
	}
}
