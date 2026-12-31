package shell

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clara/internal/apperror"
	"clara/internal/selected/devices/cloud"
	"clara/pkg/core"
	"clara/pkg/tool/shell"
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

func TestCommandIncompleteOutputNeverReportsSuccess(t *testing.T) {
	for _, err := range []error{nil, errors.New("connection lost")} {
		result, runErr := desktopCommandResult(t.Context(), shell.CommandResult{Output: "partial", TimedOut: err == nil}, err)
		if runErr != nil || !result.IsError || strings.HasPrefix(result.Content, "Exit 0") || !strings.Contains(result.Content, "partial") {
			t.Fatalf("lost partial result: %+v %v", result, runErr)
		}
	}
}

func TestDesktopCommandPagesPartialOutputAfterStop(t *testing.T) {
	out := &savedCommandOutput{}
	ctx, cancel := context.WithCancel(core.WithToolLimits(t.Context(), core.ToolLimits{Store: out, OutputBytes: 96}))
	cancel()
	command := shell.CommandResult{Output: strings.Repeat("partial", 128)}
	issue := apperror.Wrap(context.Canceled, device.DesktopOutcomeUnknown, "device_outcome_unknown: stopped", nil)
	result, err := desktopCommandResult(ctx, command, issue)
	if err != nil || !result.IsError || !result.Paged || !strings.Contains(result.Content, "read") || !strings.Contains(result.Content, device.DesktopOutcomeUnknown) || out.text != issue.Error()+"\n"+command.Output {
		t.Fatalf("lost command evidence %+v %v", result, err)
	}
}

func TestUnsupportedDesktopCommandWasNotDispatched(t *testing.T) {
	issue := errs.New(errs.CodeUnsupported, "Command not sent. Update Clara Code.")
	result, err := desktopCommandResult(t.Context(), shell.CommandResult{}, issue)
	if err != nil || !result.IsError || result.Content != issue.Error() {
		t.Fatalf("unsupported command: %+v, %v", result, err)
	}
}
