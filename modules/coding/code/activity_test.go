package coding

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	terminaltool "clara/pkg/tool/terminal"
)

func TestMain(m *testing.M) {
	if terminaltool.RunHost() {
		return
	}
	os.Exit(m.Run())
}

func TestActualExitCodeDrivesActivity(t *testing.T) {
	workspace, err := ResolveWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shell := (&Conversation{}).shellTool(workspace)
	result, err := shell.Run(t.Context(), modelapi.ToolCall{Input: `{"command":"printf 'literal exit_code: 0\\n'; exit 7"}`})
	if err != nil {
		t.Fatal(err)
	}
	tool := session.NewToolActivity(modelapi.ToolCallContent{ToolCallID: "failed", ToolName: "shell"}, time.Now())
	tool = tool.WithResult(modelapi.ToolResultContent{ToolCallID: "failed", Result: modelapi.ToolResultOutputContentError{Error: errors.New(result.Content)}, ClientMetadata: result.Metadata}, time.Now())
	if tool.Status != "failed" || tool.ExitCode == nil || *tool.ExitCode != 7 || !strings.Contains(tool.Output, "exit_code: 0") {
		t.Fatalf("activity trusted stdout instead of the process exit status: %+v", tool)
	}
}

func TestPlanTerminalActivitiesAcrossTurns(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(name, t.TempDir())
	}
	step := 0
	model := fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		step++
		switch step {
		case 1:
			return toolReply("codemode", map[string]string{"code": `return await tools.clara__terminal__open({name:"diagnostic",command:"echo first",wait:"quiet",timeout:3})`}, 1), nil
		case 2:
			return demoText("The diagnostic window is open."), nil
		case 3:
			return toolReply("codemode", map[string]string{"code": `return await tools.clara__terminal__send({window:"diagnostic",keys:["echo last","Enter"],wait:"quiet",timeout:3})`}, 2), nil
		default:
			return demoText("Completed."), nil
		}
	}}
	c, _ := testHost(t, t.TempDir(), model)
	t.Cleanup(func() { _ = c.TerminalManager.Destroy(context.Background()) })
	finish(t, c, prompt.Plan, "Start a background diagnostic.")
	finish(t, c, prompt.Plan, "Continue in that terminal.")
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 2 {
		t.Fatalf("turns %d %v", len(turns), err)
	}
	var terminal string
	for i, op := range []string{"open", "send"} {
		var record *session.ToolActivity
		for _, cell := range turns[i].Cells {
			if cell.Tool != nil && cell.Tool.Name == "clara__terminal__"+op {
				record = cell.Tool
			}
		}
		if record == nil || record.Status != "succeeded" {
			t.Fatalf("terminal %s: %+v, cells: %+v", op, record, turns[i].Cells)
		}
		var answer struct{ Terminal, Output string }
		if err := json.Unmarshal([]byte(record.Output), &answer); err != nil || answer.Terminal == "" || !strings.Contains(answer.Output, []string{"first", "last"}[i]) {
			t.Fatalf("terminal %s: %+v %v", op, record, err)
		}
		if i == 0 {
			terminal = answer.Terminal
		} else if terminal != answer.Terminal {
			t.Fatalf("window changed: %s -> %s", terminal, answer.Terminal)
		}
	}
}

func TestParallelActivityResultsAndRepeatedCallIDs(t *testing.T) {
	currentRun := "run1"
	var records []session.ToolActivity
	log := newActivityLog(func() string { return currentRun }, func(activity session.ToolActivity) error { records = append(records, activity); return nil })
	for _, id := range []string{"a", "b"} {
		if err := log.start(modelapi.ToolCallContent{ToolCallID: id, ToolName: "read", Input: `{"path":"file.go"}`}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"b", "a"} {
		if err := log.complete(modelapi.ToolResultContent{ToolCallID: id, ToolName: "read", Result: modelapi.ToolResultOutputContentText{Text: id}}); err != nil {
			t.Fatal(err)
		}
	}
	if len(records) != 4 || records[2].CallID != "b" || records[3].CallID != "a" || records[2].Status != "succeeded" {
		t.Fatalf("out-of-order results mixed: %+v", records)
	}
	currentRun = "run2"
	_ = log.start(modelapi.ToolCallContent{ToolCallID: "a", ToolName: "read"})
	if records[4].Key() == records[0].Key() {
		t.Fatal("a later turn reused a prior tool display record")
	}
	log.finish(context.Canceled)
	if records[len(records)-1].Status != "cancelled" {
		t.Fatal("unfinished tool was not cancelled")
	}
}

func TestMultipleProgressMessagesPersistSeparately(t *testing.T) {
	model := fixtureModel{reply: func(modelapi.Call) (*modelapi.Response, error) {
		return &modelapi.Response{Content: modelapi.ResponseContent{modelapi.TextContent{Text: "First update."}, modelapi.TextContent{Text: "Second update."}}, FinishReason: modelapi.FinishReasonStop}, nil
	}}
	c, _ := testHost(t, t.TempDir(), model)
	finish(t, c, prompt.Execute, "Show progress.")
	turns, err := c.Store.Turns()
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, cell := range turns[0].Cells {
		if cell.Kind == "assistant" {
			texts = append(texts, cell.Text)
		}
	}
	if len(texts) != 2 || texts[0] != "First update." || texts[1] != "Second update." {
		body, _ := json.Marshal(turns)
		t.Fatalf("progress messages merged or duplicated: %s", body)
	}
}
