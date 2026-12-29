package verification

import (
	"errors"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestVerificationUsesOnlyCompletedScriptReceipts(t *testing.T) {
	const verdict = `{"status":"passed","evidence":"from receipt"}`
	script := core.ScriptMetadata{Complete: true, Resumed: true, Calls: []core.ScriptReceipt{
		{Name: Name, Stop: true, Rejected: true, Metadata: "rejected"},
		{Name: Name, Stop: true, Metadata: verdict},
	}}
	record := model.ToolResultContent{ToolName: "codemode", StopTurn: true, Result: model.ToolResultOutputContentText{}}
	check := func(want string) {
		t.Helper()
		record.ClientMetadata = model.WithResponseMetadata(tool.Result{}, script).Metadata
		result := &core.AgentResult{
			Response: model.Response{Content: model.ResponseContent{model.TextContent{Text: "earlier progress"}}},
			Steps:    []core.StepResult{{Response: model.Response{Content: model.ResponseContent{record}}}},
		}
		if got := Result(result); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check(verdict)
	script.Complete = false
	check("")
	script.Complete = true
	record.StopTurn = false
	check("")
	record.StopTurn = true
	record.Result = model.ToolResultOutputContentError{Error: errors.New("interrupted")}
	check("")
}
