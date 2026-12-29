// Package shell runs commands locally or over SSH and tracks their output.
package shell

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/tool"
)

type Output struct {
	Output         string `json:"output"`
	ExitCode       int    `json:"exitCode"`
	Truncated      bool   `json:"truncated"`
	FullOutputPath string `json:"fullOutputPath,omitempty"`
}

// New treats a successful plain text callback result as stdout with exit code zero.
// Return ResultForExit to report a nonzero exit or incomplete output.
func New(run func(context.Context, string) (tool.Result, error)) tool.Tool {
	return WithOptions("", 0, func(ctx context.Context, command, cwd string, timeout time.Duration) (tool.Result, error) {
		if cwd != "" {
			return tool.ErrorResult("This callback does not support cwd."), nil
		}
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		result, err := run(ctx, command)
		if ctx.Err() == context.DeadlineExceeded {
			reportShellTimeout(&result, timeout)
		}
		if err == nil && !result.IsError && result.ScriptValue == nil && ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, err
	})
}

// WithOptions lets the execution host enforce the requested duration.
// Remote runners must be able to return the last output after a timeout.
func WithOptions(description string, timeout time.Duration, run func(context.Context, string, string, time.Duration) (tool.Result, error)) tool.Tool {
	type input struct {
		Command string   `json:"command" minLength:"1" description:"Command to execute."`
		Cwd     string   `json:"cwd,omitempty" description:"Working directory for this invocation only. Use a native path on Code or a remote directory URI on Cloud."`
		Timeout *float64 `json:"timeout,omitempty" minimum:"1e-9" description:"Positive timeout in seconds, including fractional seconds. Omit to use the host default."`
	}
	if description == "" {
		description = "Run one shell command and wait for completion. Scripts receive combined stdout and stderr in output, plus exitCode even on nonzero exit. If truncated, use fullOutputPath as the ref for read."
	}
	return tool.Func(tool.Definition{
		Name: "shell", Description: description, Timeout: timeout,
		OutputSchema: tool.ResultSchema[Output](),
		Effects:      []tool.Effect{tool.EffectExecute},
	}, func(ctx context.Context, in input) (tool.Result, error) {
		if strings.TrimSpace(in.Command) == "" {
			return tool.ErrorResult("command is required"), nil
		}
		var requested time.Duration
		if in.Timeout != nil {
			const maxSeconds = float64(math.MaxInt64) / float64(time.Second)
			requested = time.Duration(*in.Timeout * float64(time.Second))
			if requested <= 0 || *in.Timeout >= maxSeconds {
				return tool.ErrorResult(fmt.Sprintf("timeout must be at least 1 ns and less than %g seconds.", maxSeconds)), nil
			}
		}
		result, err := run(ctx, in.Command, in.Cwd, requested)
		if err != nil || result.IsError || result.ScriptValue != nil || result.Type != "text" {
			return result, err
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		value := Output{Output: result.Content}
		limits := core.ToolLimitsFrom(ctx)
		if !result.Paged && limits.Store != nil && len(result.Content) > limits.OutputBytes {
			result = core.PageToolResult(ctx, result)
			if result.IsError {
				return result, nil
			}
			value.truncate(limits.OutputBytes, result.OriginalOutput.Ref)
		}
		result.ScriptValue = value
		return result, nil
	})
}

func (value *Output) truncate(n int, ref string) {
	output := value.Output
	end := n / 2
	for end > 0 && !utf8.RuneStart(output[end]) {
		end--
	}
	tail := len(output) - n/2
	for tail < len(output) && !utf8.RuneStart(output[tail]) {
		tail++
	}
	value.Truncated = true
	value.FullOutputPath = ref
	value.Output = fmt.Sprintf("%s\n\n[... %d bytes omitted ...]\n\n%s", output[:end], tail-end, output[tail:])
}

func reportShellTimeout(result *tool.Result, timeout time.Duration) {
	if timeout > 0 && strings.HasPrefix(result.Content, "Command timed out.") {
		result.Content = fmt.Sprintf("Command timed out after %g seconds.", timeout.Seconds()) + strings.TrimPrefix(result.Content, "Command timed out.")
	}
}

func (s *Commands) Shell() tool.Tool {
	return WithOptions("", 0, func(ctx context.Context, command, cwd string, timeout time.Duration) (tool.Result, error) {
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		proc, err := s.Runner.Start(ctx, Spec{Command: command, Workdir: cwd, NoTimeout: true, OneShot: true, MaxOutput: s.BufferBytes})
		if err != nil {
			return tool.Result{}, err
		}
		return Wait(ctx, proc, timeout)
	})
}

// Wait collects the final partial output even when cancellation wins the
// race with Poll. Closing the process first keeps this a single execution.
func Wait(ctx context.Context, proc Process, timeout time.Duration) (tool.Result, error) {
	stream := NewStream(ctx)
	// The saved result and the live stream share one filtered buffer.
	stream.retain = true
	for {
		poll, err := proc.Poll(ctx, time.Second)
		_, _ = stream.WriteString(poll.Output)
		if err == nil && poll.Running {
			continue
		}
		closeErr := proc.Close()
		if err != nil && ctx.Err() != nil {
			poll, _ = proc.Poll(context.WithoutCancel(ctx), time.Nanosecond)
			_, _ = stream.WriteString(poll.Output)
		}
		result := CommandResult{Timeout: timeout, ExitCode: poll.ExitCode, TimedOut: poll.TimedOut, ShellExitAfter: poll.ShellExitAfter}
		if streamErr := stream.Close(); streamErr != nil {
			result.StreamError = streamErr.Error()
		}
		return result.shellResult(ctx, stream.output.String(), errors.Join(err, closeErr))
	}
}

func ResultForExit(ctx context.Context, output string, code int, timedOut bool, err error) (tool.Result, error) {
	return (CommandResult{Output: output, ExitCode: code, TimedOut: timedOut}).ShellResult(ctx, err)
}

func (r CommandResult) ShellResult(ctx context.Context, err error) (tool.Result, error) {
	return r.shellResult(ctx, r.PlainOutput(), err)
}

func (r CommandResult) shellResult(ctx context.Context, output string, err error) (tool.Result, error) {
	code, timedOut := r.ExitCode, r.TimedOut
	header := fmt.Sprintf("Exit %d", code)
	switch {
	case timedOut || ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded):
		header = "Command timed out. Output may be incomplete."
		if r.ShellExitAfter > 0 {
			header = fmt.Sprintf("Command timed out. The shell exited with code %d after %g seconds, but background processes it started kept writing output until the timeout.", code, r.ShellExitAfter.Round(time.Millisecond).Seconds())
		}
	case ctx.Err() == context.Canceled || errors.Is(err, context.Canceled):
		header = "Command aborted. Output may be incomplete."
	case err != nil:
		header = "Command failed: " + err.Error()
	}
	completed := !timedOut && ctx.Err() == nil && err == nil
	result := tool.Result{Type: "text", IsError: !completed || code != 0, Paged: true}
	details := Details{ExitCode: code, Incomplete: !completed, StreamError: r.StreamError,
		TimedOut:  timedOut || errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded),
		Cancelled: errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled)}
	result = details.Attach(ctx, result, output)
	value := Output{Output: output, ExitCode: code}
	limits := core.ToolLimitsFrom(ctx)
	text := output
	if n := limits.OutputBytes; len(output) > n && limits.Store != nil {
		ref := details.Ref
		if details.SaveError != "" {
			result.ScriptDiagnostic = fmt.Sprintf("Saving full output failed: %v. Do not repeat the command to recover output.", details.SaveError)
			text = result.ScriptDiagnostic + "\n" + output
		} else {
			value.truncate(n, ref)
			start := len(output) - n
			// Keep whole lines unless the last line alone exceeds the preview.
			if next := strings.IndexByte(output[start-1:], '\n'); next >= 0 && start+next < len(output) {
				start += next
			} else {
				for start < len(output) && !utf8.RuneStart(output[start]) {
					start++
				}
			}
			result.ScriptDiagnostic = fmt.Sprintf("Full output: tools.read({ref:%q,byte_offset:0})", ref)
			text = fmt.Sprintf("[First %d bytes omitted. %s]\n%s", start, result.ScriptDiagnostic, output[start:])
		}
	}
	result.Content = header + "\n" + text
	if timedOut || ctx.Err() == context.DeadlineExceeded {
		reportShellTimeout(&result, r.Timeout)
	}
	if completed {
		result.ScriptValue = value
	}
	return result, nil
}
