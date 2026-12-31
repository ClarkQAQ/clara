package terminal

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func TestCompactionQueuesComposerInputs(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "alpha", "First skill")
	path := writeTestImage(t, a)
	for _, text := range []string{"first", "second"} {
		a.submit(text)
		finishGoalViewTurn(t, a)
	}
	a.view.Color = true
	a.mode = prompt.Plan
	a.submit("/compact")
	enter := func(input string) {
		t.Helper()
		a.handle(tui.Key{Code: "text", Text: input})
		a.handle(tui.Key{Code: "enter"})
	}
	enter(`/attach "` + path + `"`)
	if a.attachmentResults == nil {
		t.Fatal("/attach did not start loading")
	}
	a.acceptAttachments(<-a.attachmentResults)
	a.handle(tui.Key{Code: "ctrl-g"})
	if a.picker == nil || a.picker.kind != "attachments" {
		t.Fatal("missing attachment picker")
	}
	a.handle(tui.Key{Code: "escape"})
	a.handle(tui.Key{Code: "text", Text: " $al"})
	if !strings.Contains(strings.Join(a.pane().Rows, "\n"), "First skill") {
		t.Fatal("missing skill picker")
	}
	a.handle(tui.Key{Code: "tab"})
	enter("check")
	a.handle(tui.Key{Code: "paste", Text: path})
	a.handle(tui.Key{Code: "enter"})
	enter("/queue follow later")
	const first = "[Image #1] $alpha check"
	rows := a.queueRows()
	if a.run != nil || len(rows) != 3 || !strings.Contains(rows[0], "Pending steering #1") ||
		!strings.Contains(rows[0], tui.Accent+"[Image #1]"+tui.Reset) || !strings.Contains(rows[0], tui.Accent+"$alpha"+tui.Reset) ||
		!strings.Contains(rows[1], "Pending steering #2") || !strings.Contains(rows[2], "Follow-up queued #3") {
		t.Fatalf("pending inputs: %q", rows)
	}
	enter("/queue")
	a.handle(tui.Key{Code: "down"})
	a.handle(tui.Key{Code: "down"})
	a.handle(tui.Key{Code: "enter"})
	if a.editor.text != "later" || len(a.queueRows()) != 2 {
		t.Fatalf("edit pending input: %q, %q", a.editor.text, a.queueRows())
	}
	a.handle(tui.Key{Code: "left"})
	result := <-a.op
	a.stopOp()
	a.op = nil
	a.finishCompaction(result.err)
	if result.err != nil || !result.compacted || a.run == nil || !a.runPlanning {
		t.Fatalf("compaction: %+v, output %s", result, a.view.Buffer.String())
	}
	finishGoalViewTurn(t, a)
	if a.editor.text != "later" || a.editor.at != 4 || len(a.queueRows()) != 0 {
		t.Fatalf("draft after compaction: %+v", a.editor)
	}
	turn, err := a.conv.Store.ReadTurn(2)
	if err != nil || !turn.Planning || turn.Prompt != first || len(turn.Attachments) != 1 ||
		len(turn.Cells) == 0 || turn.Cells[0].Kind != "user" || turn.Cells[0].Text != path || a.conv.Store.TurnCount() != 3 {
		t.Fatalf("turn after compaction: %+v, %v", turn, err)
	}
	if out := a.view.Buffer.String(); strings.Count(out, tui.Accent+"$alpha"+tui.Reset) != 1 || strings.Count(out, tui.Accent+"[Image #1]"+tui.Reset) != 1 {
		t.Fatalf("sent prompts: %q", out)
	}
}

func TestCompactionReturnsQueuedInputsOnErrorOrInterrupt(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		a := testApp(t)
		if interrupt {
			a.submit("earlier")
			finishGoalViewTurn(t, a)
		}
		terminalSkill(t, a, "alpha", "First skill")
		image, err := coding.LoadAttachment(t.Context(), a.host.Config.Home, a.space.Cwd, writeTestImage(t, a), a.host.Config.Images)
		if err != nil {
			t.Fatal(err)
		}
		a.submit("/compact")
		original := a.op
		a.submit("/search other")
		if a.op != original || a.editor.text != "/search other" {
			t.Fatal("search replaced compaction")
		}
		a.setDraft("$alpha [Image #1]", []session.Attachment{image})
		a.handle(tui.Key{Code: "enter"})
		a.submit("/queue edit 1")
		if a.editor.text != "$alpha [Image #1]" || len(a.attachments) != 1 || len(a.queueRows()) != 0 {
			t.Fatalf("withdrawn message: %+v", a.editor)
		}
		a.handle(tui.Key{Code: "enter"})
		a.submit("next")
		a.setDraft("draft [Image #1]", []session.Attachment{image})
		result := <-a.op
		if interrupt {
			// Esc can reach the UI before it processes a completed summary.
			if result.err != nil || !result.compacted {
				t.Fatalf("compaction: %+v", result)
			}
			a.handle(tui.Key{Code: "escape"})
		} else if result.err == nil {
			t.Fatal("expected compaction to fail on empty history")
		}
		a.stopOp()
		a.op = nil
		a.finishCompaction(result.err)
		if a.run != nil || a.busy() || len(a.queueRows()) != 0 || len(a.editor.skills) != 1 || len(a.attachments) != 2 ||
			a.editor.text != "$alpha [Image #1]\nnext\ndraft [Image #2]" {
			t.Fatalf("lost draft after compaction, interrupt=%v: %+v", interrupt, a.editor)
		}
	}
}

func TestQueuedPromptHighlightsSurviveDeliveryAndReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := testApp(t)
		terminalSkill(t, a, "alpha", "First skill")
		file, err := coding.LoadAttachment(t.Context(), a.host.Config.Home, a.space.Cwd, writeTestImage(t, a), a.host.Config.Images)
		if err != nil {
			t.Fatal(err)
		}
		a.view.Color = true
		a.start("CANCEL_SLOW_TURN")
		if a.run == nil {
			t.Fatal(a.view.Buffer.String())
		}
		a.setDraft("/queue follow [Image #1]$alpha check [Image #2]", []session.Attachment{file})
		a.handle(tui.Key{Code: "enter"})
		const highlighted = tui.Accent + "[Image #1]" + tui.Reset + tui.Accent + "$alpha" + tui.Reset
		check := func(output string) {
			t.Helper()
			if strings.Count(output, highlighted) != 1 || strings.Contains(output, tui.Accent+"[Image #2]") {
				t.Fatalf("unexpected queued prompt styles: %q", output)
			}
		}
		check(strings.Join(a.queueRows(), "\n"))
		if _, err := a.run.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		finishGoalViewTurn(t, a)
		check(a.view.Buffer.String())
		turn, err := a.conv.Store.ReadTurn(0)
		if err != nil {
			t.Fatal(err)
		}
		a.view.Buffer.Reset()
		a.view.paintCells(savedTurnCells(turn, true))
		check(a.view.Buffer.String())
		if strings.Contains(a.view.Buffer.String(), file.Filename) {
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
	a.handle(tui.Key{Code: "down"})
	a.handle(tui.Key{Code: "enter"})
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
