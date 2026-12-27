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
	item := CommandTool(store, nil, "one", func() string { return DefaultCwd }, false)
	if info := item.Info(); info.Timeout != 31*time.Minute || !strings.Contains(info.Description, "30m") || !strings.Contains(info.Description, "10000") {
		t.Fatalf("command description or deadline: %v", info.Timeout)
	}
	line := strings.Repeat("x", 1024)
	input, _ := json.Marshal(Command{Script: "for i in {1..1025}; do echo " + line + "; done"})
	out := &savedCommandOutput{}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: out, OutputBytes: 64 << 10})
	result, err := item.Run(ctx, model.ToolCall{Input: string(input)})
	if err != nil || result.IsError || !strings.Contains(result.Content, "read_output") || out.text != "Exit 0\n"+strings.Repeat(line+"\n", 1025) {
		t.Fatalf("saved %d bytes, result %.120q, err %v", len(out.text), result.Content, err)
	}
}

func TestCommandIncompleteOutputNeverReportsSuccess(t *testing.T) {
	for _, err := range []error{nil, errors.New("connection lost")} {
		result, runErr := commandResult("partial", 0, err == nil, err)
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
