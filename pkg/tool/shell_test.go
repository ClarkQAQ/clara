package tool

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/model"
)

func TestCommandCatalogExposesShell(t *testing.T) {
	commands := NewCommands(NewLocal())
	tools := commands.All()
	if len(tools) != 1 || tools[0].Info().Name != "shell" {
		t.Fatalf("command catalog %v", toolNames(tools))
	}
	if err := PlanExploration(t.Context(), tools[0].Info(), model.ToolCall{}); err != nil {
		t.Fatalf("shell unavailable in Plan Mode: %v", err)
	}
	legacy := tools[0].Info()
	legacy.Name = "bash"
	if err := PlanExploration(t.Context(), legacy, model.ToolCall{}); err == nil || subagentNamespace(legacy.Name) != "" {
		t.Fatal("legacy command was granted")
	}
}

func TestShellPreservesFailureAndFullOutput(t *testing.T) {
	full := strings.Repeat("前🙂后", 20)
	store := savedResults{}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{OutputBytes: 25, Store: store})
	r, err := ShellResult(ctx, full, 13, false, nil)
	if err != nil || !r.IsError || !strings.HasPrefix(r.Content, "Exit 13\n") || !utf8.ValidString(r.Content) {
		t.Fatalf("failed command: %+v, %v", r, err)
	}
	if !strings.Contains(r.Metadata, `"shell_output"`) || strings.Contains(r.Metadata, `"bash_output"`) {
		t.Fatalf("command metadata: %s", r.Metadata)
	}
	b, ok := r.ScriptValue.(ShellOutput)
	if !ok || b.ExitCode != 13 || !b.Truncated || !utf8.ValidString(b.Output) || !strings.Contains(b.Output, "bytes omitted") || store[b.FullOutputPath] != full {
		t.Fatalf("script value: %+v", b)
	}
}

func TestShellPlainCallbackReturnsScriptObject(t *testing.T) {
	const output = `{"ready":true}`
	const args = `{"command":"demo"}`
	run := func(context.Context, string) (Result, error) { return TextResult(output), nil }
	shell := Shell(run)
	got, err := shell.Run(t.Context(), model.ToolCall{Input: args})
	if err != nil || got.IsError || got.Content != output || got.ScriptValue != (ShellOutput{Output: output}) {
		t.Fatalf("plain text callback: %+v, %v", got, err)
	}
	store := savedResults{}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: store, OutputBytes: 8})
	custom := ShellWithOptions("", 0, func(ctx context.Context, command string, timeout time.Duration) (Result, error) {
		return run(ctx, command)
	})
	got, err = custom.Run(ctx, model.ToolCall{Input: args})
	value, ok := got.ScriptValue.(ShellOutput)
	if err != nil || got.IsError || !ok || !value.Truncated || value.ExitCode != 0 || store[value.FullOutputPath] != output || !strings.Contains(value.Output, "bytes omitted") {
		t.Fatalf("paged text callback: %+v, %v", got, err)
	}
	for _, fail := range []func(context.Context, string) (Result, error){
		func(context.Context, string) (Result, error) { return ErrorResult("launch failed"), nil },
		func(ctx context.Context, _ string) (Result, error) {
			<-ctx.Done()
			return TextResult("partial"), nil
		},
	} {
		got, err := Shell(fail).Run(t.Context(), model.ToolCall{Input: `{"command":"demo","timeout":0.001}`})
		if err == nil && !got.IsError || got.ScriptValue != nil {
			t.Fatalf("incomplete callback accepted: %+v, %v", got, err)
		}
	}
}

func TestShellTimeoutAndLaunchAreExceptions(t *testing.T) {
	shell := Shell(func(ctx context.Context, command string) (Result, error) {
		if command == "wait" {
			<-ctx.Done()
			return ShellResult(ctx, "partial", -1, false, ctx.Err())
		}
		return ShellResult(ctx, "", -1, false, errors.New("failed to launch"))
	})
	for input, want := range map[string]string{
		`{"command":"wait","timeout":0.001}`: "timed out",
		`{"command":"start"}`:                "failed to launch",
		`{"command":"wait","timeout":0}`:     "minimum",
		`{"command":"wait","timeout":1e-10}`: "minimum",
		`{"command":"wait","timeout":1e12}`:  "less than",
	} {
		r, err := shell.Run(t.Context(), model.ToolCall{Input: input})
		if err != nil || !r.IsError || r.ScriptValue != nil || !strings.Contains(r.Content, want) {
			t.Errorf("input=%s result=%+v error=%v", input, r, err)
		}
	}
}

func TestShellSelectionPOSIX(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell selection")
	}
	for _, tc := range []struct{ configured, want string }{{"", "sh"}, {"/bin/zsh", "zsh"}, {"/usr/local/bin/fish", "fish"}} {
		t.Setenv("SHELL", tc.configured)
		if got := LocalShellName(); got != tc.want {
			t.Errorf("SHELL=%q: got %q, want %q", tc.configured, got, tc.want)
		}
	}
}

func TestShellOneShot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	shell := NewCommands(NewLocal()).Shell()
	for _, tc := range []struct {
		input, want string
		exit        int
	}{
		{`{"command":"cat; printf ready","timeout":2}`, "ready", 0},
		{`{"command":"printf partial; sleep 10","timeout":0.5}`, "Command timed out after 0.5 seconds. Output may be incomplete.\npartial", -1},
		{`{"command":"(sleep 2.2; printf after) & exit 7","timeout":6}`, "after", 7},
		{`{"command":"(sleep 12; printf late) & exit 3","timeout":0.5}`, "The shell exited with code 3 after", -1},
	} {
		r, err := shell.Run(t.Context(), model.ToolCall{Input: tc.input})
		value, ok := r.ScriptValue.(ShellOutput)
		if err != nil || !strings.Contains(r.Content, tc.want) || r.IsError != (tc.exit != 0) || ok != (tc.exit >= 0) || ok && (value.ExitCode != tc.exit || value.Output != tc.want) {
			t.Errorf("%s => %+v, %v", tc.input, r, err)
		}
	}
}

func TestShellCleanOutputAndLinePreview(t *testing.T) {
	store := savedResults{}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{OutputBytes: 8, Store: store})
	r, err := ShellResult(ctx, "\x1b[31mfirst\x1b[0m\r\nnext\n\x1b]0;title\x07end\n", 0, false, nil)
	v, ok := r.ScriptValue.(ShellOutput)
	if err != nil || !ok || !v.Truncated || store[v.FullOutputPath] != "first\nnext\nend\n" || !strings.HasSuffix(r.Content, "]\nend\n") || !strings.HasPrefix(v.Output, "firs") || !strings.HasSuffix(v.Output, "end\n") || !strings.Contains(r.ScriptDiagnostic, "read_output") {
		t.Fatalf("preview: %+v, %v", r, err)
	}
}

func TestShellStreamBoundaries(t *testing.T) {
	raw := "\ufefffirst\x1b[32m🙂\x1b[0m\nnext\x1b]0;secret\x1b\\文\n\x1b(Bl\ufeffast\xf0\x9f"
	want := "first🙂\nnext文\nl\ufeffast�"
	var live strings.Builder
	stream := NewShellStream(core.WithToolOutput(t.Context(), func(offset int64, chunk string) error {
		if offset != int64(live.Len()) || !utf8.ValidString(chunk) {
			t.Errorf("invalid chunk %d %q", offset, chunk)
		}
		live.WriteString(chunk)
		return nil
	}))
	for _, b := range []byte(raw) {
		_, _ = stream.Write([]byte{b})
	}
	plain := CommandResult{Output: raw}.PlainOutput()
	if err := stream.Close(); err != nil || live.String() != want || plain != want {
		t.Fatalf("stream %q final %q err %v", live.String(), plain, err)
	}
}

func TestShellStreamFailurePreservesResult(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	out := savedResults{}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: out})
	ctx = core.WithToolOutput(ctx, func(int64, string) error { return errors.New("observer closed") })
	r, err := NewCommands(NewLocal()).Shell().Run(ctx, model.ToolCall{Input: `{"command":"printf done"}`})
	d := ShellOutputDetails(r.Metadata)
	if err != nil || r.IsError || d == nil || d.Incomplete || d.StreamError != "observer closed" || out[d.Ref] != "done" || r.ScriptValue != (ShellOutput{Output: "done"}) {
		t.Fatalf("observer changed command result: %+v, %v", r, err)
	}
}

func TestShellDetailsRetainAllOutputSizes(t *testing.T) {
	for _, n := range []int{0, 1, 16383, 16384, 16385, 50 << 10, (512 << 10) - 1, 512 << 10, (512 << 10) + 1, 2 << 20} {
		out := savedResults{}
		ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: out})
		text := strings.Repeat("x", n)
		result, err := ShellResult(ctx, text, 1, false, nil)
		detail := ShellOutputDetails(result.Metadata)
		if err != nil || detail == nil || detail.Bytes != int64(n) || detail.Incomplete || detail.Ref == "" || out[detail.Ref] != text {
			t.Fatalf("bytes %d, detail %+v, err %v", n, detail, err)
		}
		value := result.ScriptValue.(ShellOutput)
		if value.Truncated != (n > 512<<10) || !value.Truncated && value.FullOutputPath != "" {
			t.Fatalf("changed script contract for %d bytes", n)
		}
	}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: failedOutputStore{}})
	result, _ := ShellResult(ctx, "partial", -1, true, nil)
	if detail := ShellOutputDetails(result.Metadata); detail == nil || detail.Ref != "" || !detail.Incomplete || !detail.TimedOut || !strings.Contains(detail.SaveError, "disk full") {
		t.Fatalf("incomplete output lost: %+v", detail)
	}
}
