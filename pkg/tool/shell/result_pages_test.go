package shell

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/model"
	filestool "clara/pkg/tool/files"
	"clara/pkg/tool/internal/tooltest"
)

func TestCommandBurstRetainsUnreadOutputAndPartialRune(t *testing.T) {
	capture := newCapture(32)
	text := strings.Repeat("a", 1<<20+5)
	_, _ = capture.Write([]byte(text + "\xe7"))
	if tail, offset := capture.snapshot(); len(tail) > 32 || offset == 0 || !utf8.ValidString(tail) {
		t.Fatalf("tail %d offset %d", len(tail), offset)
	}
	if got := capture.drain(false); got != text {
		t.Fatalf("received %d of %d bytes", len(got), len(text))
	}
	_, _ = capture.Write([]byte("\x95\x8c"))
	if got := capture.drain(true); got != "界" {
		t.Fatalf("split rune %q", got)
	}
}

func TestSSHCommandPreservesBurstAndReportsTransportLoss(t *testing.T) {
	text := strings.Repeat("文", 400000)
	p := sshProcess{processIO: processIO{output: newCapture(1024), done: make(chan struct{}), started: time.Now()}}
	_, _ = p.output.Write([]byte(text))
	disconnected := errors.New("transport disconnected")
	p.finish(disconnected)
	got, err := p.Poll(t.Context(), time.Second)
	if !errors.Is(err, disconnected) || got.Output != text || got.Running {
		t.Fatalf("returned %d bytes, transport status: %v", len(got.Output), err)
	}
}

type outputRunner struct {
	*sshProcess
	starts int
}

func (p *outputRunner) Start(context.Context, Spec) (Process, error) {
	p.starts++
	return p, nil
}

func (p *outputRunner) Close() error { return nil }

func TestCommandsRetainOutputOnDisconnect(t *testing.T) {
	for _, phase := range []string{"start", "poll", "completed"} {
		t.Run(phase, func(t *testing.T) {
			store := tooltest.Store{}
			ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: store, OutputBytes: 512 << 10})
			p := &outputRunner{sshProcess: &sshProcess{processIO: processIO{output: newCapture(1024), done: make(chan struct{}), started: time.Now()}}}
			commands := NewCommands(p)
			defer commands.Close()
			spec := Spec{Command: "fixture"}
			var id string
			if phase != "start" {
				start, err := commands.Start(ctx, spec, time.Millisecond)
				if err != nil || start.IsError || start.Terminal.ID == "" {
					t.Fatalf("start: %s %v", start.Content, err)
				}
				id = start.Terminal.ID
			}
			text := strings.Repeat("文", 400000)
			_, _ = p.output.Write([]byte(text))
			p.finish(errors.New("transport disconnected"))
			close(p.done)
			if phase == "completed" {
				if err := commands.Refresh(ctx); err != nil {
					t.Fatal(err)
				}
			}
			var result CommandOutput
			var err error
			if phase == "start" {
				result, err = commands.Start(ctx, spec, time.Millisecond)
			} else {
				result, err = commands.Poll(ctx, id, "", 0)
			}
			if err != nil || !result.IsError || !strings.Contains(result.Content, "transport disconnected") ||
				strings.Contains(result.Content, "exit_code: 0") || !strings.Contains(result.Content, "read") {
				t.Fatalf("disconnect: %.120s %v", result.Content, err)
			}
			first, _, _ := strings.Cut(result.Content, "\n[bytes ")
			ctx = core.WithToolLimits(ctx, core.ToolLimits{Store: store, OutputBytes: len(text)})
			rest, err := new(filestool.Files).Read().Run(ctx, model.ToolCall{Input: fmt.Sprintf(`{"ref":"0","byte_offset":%d}`, len(first))})
			if err != nil || rest.IsError || !strings.HasSuffix(first+rest.Content, text) || p.starts != 1 || len(store) != 1 {
				t.Fatalf("continuation lost output: %d bytes, starts=%d saved=%d %v", len(rest.Content), p.starts, len(store), err)
			}
		})
	}
}

type failedOutputStore struct{ tooltest.Store }

func (failedOutputStore) Put(context.Context, string) (string, error) {
	return "", errors.New("disk full")
}

func TestCommandsPreserveStatusOnSaveFailure(t *testing.T) {
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: failedOutputStore{}, OutputBytes: 8})
	p := &outputRunner{sshProcess: &sshProcess{processIO: processIO{output: newCapture(1024), done: make(chan struct{}), started: time.Now()}}}
	commands := NewCommands(p)
	defer commands.Close()
	_, _ = p.output.Write([]byte(strings.Repeat("文", 100)))
	start, err := commands.Start(ctx, Spec{Command: "fixture"}, time.Millisecond)
	id := start.Terminal.ID
	if err != nil || !start.IsError || id == "" || start.Terminal.Status != "running" ||
		!strings.Contains(start.Content, "running: true") || !strings.Contains(start.Content, "disk full") || strings.Contains(start.Content, "read") {
		t.Fatalf("failed to keep command status: %s %v", start.Content, err)
	}
	_, _ = p.output.Write([]byte(strings.Repeat("文", 100)))
	p.markTimedOut()
	p.finish(nil)
	close(p.done)
	end, err := commands.Poll(ctx, id, "", 0)
	if err != nil || !end.IsError || !strings.Contains(end.Content, "timed_out: true") || !strings.Contains(end.Content, "exit_code:") ||
		!strings.Contains(end.Content, "disk full") || !strings.Contains(end.Content, "bytes unavailable") || p.starts != 1 {
		t.Fatalf("failed to keep exit status: %s %v", end.Content, err)
	}
}
