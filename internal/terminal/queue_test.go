package terminal

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/coding"
	session "clara/internal/store/code"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestQueuedPromptHighlightsSurviveDeliveryAndReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := testApp(t)
		terminalSkill(t, a, "alpha", "First skill")
		file, err := coding.LoadAttachment(t.Context(), a.host.Config.Home, a.space.Cwd, writeTestImage(t, a), a.host.Config.Images)
		if err != nil {
			t.Fatal(err)
		}
		a.view.color = true
		a.start("CANCEL_SLOW_TURN", false)
		if a.run == nil {
			t.Fatal(a.view.buf.String())
		}
		a.setDraft("/queue follow [Image #1]$alpha check [Image #2]", []session.Attachment{file})
		a.handle(key{code: "enter"})
		const highlighted = accent + "[Image #1]" + reset + accent + "$alpha" + reset
		check := func(output string) {
			t.Helper()
			if strings.Count(output, highlighted) != 1 || strings.Contains(output, accent+"[Image #2]") {
				t.Fatalf("unexpected queued prompt styles: %q", output)
			}
		}
		check(strings.Join(a.queueRows(), "\n"))
		if _, err := a.run.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		finishGoalViewTurn(t, a)
		check(a.view.buf.String())
		turn, err := a.conv.Store.ReadTurn(0)
		if err != nil {
			t.Fatal(err)
		}
		a.view.buf.Reset()
		a.view.paintCells(savedTurnCells(turn, true))
		check(a.view.buf.String())
		if strings.Contains(a.view.buf.String(), file.Filename) {
			t.Fatal("resumed history exposed attachment details")
		}
	})
}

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

func TestQueueCommandsKeepFollowUpText(t *testing.T) {
	a := testApp(t)
	run, err := a.conv.Session.Start(t.Context(), core.AgentStreamCall{
		Prompt: "start",
		PrepareStep: func(ctx context.Context, _ core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			<-ctx.Done()
			return ctx, core.PrepareStepResult{}, ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer run.Cancel()
	a.run = run
	const text = "Check A  B\n  /clear"
	a.submit("/queue follow " + text)
	pending := a.conv.Session.InputQueue().Pending
	if len(pending) != 1 || !pending[0].FollowUp || queueText(pending[0]) != text {
		t.Fatalf("pending follow-up: %v", pending)
	}
	a.submit("/queue edit #1")
	if len(a.queueRows()) > 0 || a.editor.text != text {
		t.Fatalf("editing pending input: %q", a.editor.text)
	}
	a.submit("/run cancel")
	_, _ = run.Wait(t.Context())
}
