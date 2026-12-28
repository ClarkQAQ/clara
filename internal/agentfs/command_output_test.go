package agentfs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"clara/internal/apperror"
	"clara/internal/device"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

type savedCommandOutput struct{ text string }

func (o *savedCommandOutput) Put(ctx context.Context, text string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	o.text = text
	return "command", nil
}
func (o *savedCommandOutput) Get(context.Context, string) (string, error) { return o.text, nil }

func TestLocalCommandUsesConfiguredDeadlineAndFullCapture(t *testing.T) {
	store, _ := workspaceStore(t)
	item := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{FFmpegEnabled: true})
	if info := item.Info(); info.Timeout != 31*time.Minute || !strings.Contains(info.Description, "30m") || !strings.Contains(info.Description, "10000") {
		t.Fatalf("command description or deadline: %v", info.Timeout)
	}
	line := strings.Repeat("x", 1024)
	input, _ := json.Marshal(map[string]string{"command": "for i in {1..1025}; do echo " + line + "; done"})
	out := &savedCommandOutput{}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: out, OutputBytes: 64 << 10})
	result, err := item.Run(ctx, model.ToolCall{Input: string(input)})
	value, ok := result.ScriptValue.(tool.BashOutput)
	if err != nil || result.IsError || !ok || !value.Truncated || value.FullOutputPath != "command" || !strings.Contains(result.Content, "read_output") || out.text != strings.Repeat(line+"\n", 1025) {
		t.Fatalf("saved %d bytes, result %.120q, err %v", len(out.text), result.Content, err)
	}
}

func TestCommandIncompleteOutputNeverReportsSuccess(t *testing.T) {
	for _, err := range []error{nil, errors.New("connection lost")} {
		result, runErr := desktopCommandResult(t.Context(), tool.CommandResult{Output: "partial", TimedOut: err == nil}, err)
		if runErr != nil || !result.IsError || strings.HasPrefix(result.Content, "Exit 0") || !strings.Contains(result.Content, "partial") {
			t.Fatalf("lost partial result: %+v %v", result, runErr)
		}
	}
}

func TestDesktopCommandPagesPartialOutputAfterStop(t *testing.T) {
	out := &savedCommandOutput{}
	ctx, cancel := context.WithCancel(core.WithToolLimits(t.Context(), core.ToolLimits{Store: out, OutputBytes: 96}))
	cancel()
	command := tool.CommandResult{Output: strings.Repeat("partial", 128)}
	issue := apperror.Wrap(context.Canceled, device.DesktopOutcomeUnknown, "device_outcome_unknown: stopped", nil)
	result, err := desktopCommandResult(ctx, command, issue)
	if err != nil || !result.IsError || !result.Paged || !strings.Contains(result.Content, "read_output") || !strings.Contains(result.Content, device.DesktopOutcomeUnknown) || out.text != issue.Error()+"\n"+command.Output {
		t.Fatalf("lost command evidence %+v %v", result, err)
	}
}

func TestUnsupportedDesktopCommandWasNotDispatched(t *testing.T) {
	issue := errs.New(errs.CodeUnsupported, "Command not sent. Update Clara Code.")
	result, err := desktopCommandResult(t.Context(), tool.CommandResult{}, issue)
	if err != nil || !result.IsError || result.Content != issue.Error() {
		t.Fatalf("unsupported command: %+v, %v", result, err)
	}
}

func TestWorkspaceBashStreamsBeforeExit(t *testing.T) {
	store, _ := workspaceStore(t)
	item := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{})
	var got strings.Builder
	var first time.Time
	ctx := core.WithToolOutput(t.Context(), func(offset int64, chunk string) error {
		if offset != int64(got.Len()) {
			t.Errorf("offset %d after %d bytes", offset, got.Len())
		}
		if got.Len() == 0 && !strings.Contains(chunk, "last") {
			first = time.Now()
		}
		got.WriteString(chunk)
		return nil
	})
	result, err := item.Run(ctx, model.ToolCall{Input: `{"command":"echo first; sleep 0.3; printf last"}`})
	if err != nil || result.IsError || first.IsZero() || got.String() != "first\nlast" || result.ScriptValue.(tool.BashOutput).Output != got.String() {
		t.Fatalf("live %q result %+v %v", got.String(), result, err)
	}
}

func TestWorkspaceBashConcurrentStreamsAgree(t *testing.T) {
	store, _ := workspaceStore(t)
	item := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{})
	var live strings.Builder
	ctx := core.WithToolOutput(t.Context(), func(offset int64, chunk string) error {
		if offset != int64(live.Len()) {
			t.Errorf("offset %d after %d bytes", offset, live.Len())
		}
		live.WriteString(chunk)
		return nil
	})
	result, err := item.Run(ctx, model.ToolCall{Input: `{"command":"for i in {1..60}; do printf a >&2; done | for i in {1..60}; do printf b; done"}`})
	value, ok := result.ScriptValue.(tool.BashOutput)
	if err != nil || result.IsError || !ok || value.Output != live.String() || strings.Count(value.Output, "a") != 60 || strings.Count(value.Output, "b") != 60 {
		t.Fatalf("live %q result %+v %v", live.String(), result, err)
	}
}
