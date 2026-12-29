package prompt_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func fileExchange(name, path string) []model.Message {
	input, _ := json.Marshal(map[string]string{"path": path})
	return []model.Message{
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ToolCallPart{ToolCallID: name, ToolName: name, Input: string(input)},
		}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: name, Output: model.ToolResultOutputContentText{Text: "done"}},
		}},
	}
}

func TestHandoffTracksSuccessfulFilesAndReusesPreviousCheckpoint(t *testing.T) {
	h := []model.Message{submission("task")}
	h = append(h, fileExchange("read", "z.go")...)
	h = append(h, fileExchange("write", "a.go")...)
	h = append(h, fileExchange("edit", "failed.go")...)
	h[len(h)-1].Content[0] = model.ToolResultPart{ToolCallID: "edit", Output: model.ToolResultOutputContentError{Error: errors.New("failed")}}
	h = append(h, fileExchange("codemode", "ignored")...)
	data, err := json.Marshal(core.ScriptMetadata{Calls: []core.ScriptReceipt{
		{ID: "1", Name: "edit", Args: json.RawMessage(`{"path":"z.go"}`)},
		{ID: "2", Name: "read", Args: json.RawMessage(`{"path":"b.go"}`)},
		{ID: "3", Name: "read", Args: json.RawMessage(`{"path":"a.go"}`)},
		{ID: "4", Name: "write", Args: json.RawMessage(`{"path":"no.go"}`), Error: "missing permission"},
		{ID: "5", Name: "view", Args: json.RawMessage(`{"path":"shot.png"}`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h[len(h)-1].Content[0] = model.ToolResultPart{ToolCallID: "codemode", ClientMetadata: string(data), Output: model.ToolResultOutputContentError{Error: errors.New("last step failed")}}
	c := prompt.Compactor{Force: true}
	m := summaryModel{response: trialSummary("Original checkpoint.")}
	out, err := c.Fit(t.Context(), m, "", h, nil)
	if err != nil || len(out) != 2 {
		t.Fatal("missing first handoff", err)
	}
	if !strings.Contains(windowText(out), "<read-files>\nb.go\nshot.png\n</read-files>\n\n<modified-files>\na.go\nz.go\n</modified-files>") {
		t.Fatal("file operations did not match direct and nested tool results", windowText(out))
	}
	saved, err := json.Marshal(out[1:])
	if err != nil {
		t.Fatal(err)
	}
	var next []model.Message
	if err := json.Unmarshal(saved, &next); err != nil {
		t.Fatal(err)
	}
	next = append(next, submission("new task"))
	next = append(next, fileExchange("edit", "b.go")...)
	next = append(next, fileExchange("read", "tail.go")...)
	c.Policy = &prompt.CompactionPolicy{KeepRecentTokens: 1}
	attempts := 0
	out, err = c.Fit(t.Context(), recordingSummaryModel{generate: func(call model.Call) (*model.Response, error) {
		attempts++
		if !strings.Contains(windowText(call.Prompt), "ongoing task") {
			t.Fatal("re-summarized a handoff")
		}
		return trialSummary("Current progress."), nil
	}}, "", next, nil)
	if err != nil || attempts != 1 || len(out) != 4 {
		t.Fatalf("split turn: attempts=%d messages=%d err=%v", attempts, len(out), err)
	}
	text := windowText(out)
	if !strings.Contains(text, "Original checkpoint.") || !strings.Contains(text, "Current progress.") || strings.Count(text, "<read-files>") != 1 {
		t.Fatal("lost handoff or included stale file list", text)
	}
	if !slices.Equal(out[1].Metadata.ReadFiles, []string{"shot.png"}) || !slices.Equal(out[1].Metadata.ModifiedFiles, []string{"a.go", "b.go", "z.go"}) || out[2].Content[0].(model.ToolCallPart).Input != `{"path":"tail.go"}` {
		t.Fatal("expected updated file operations only for the summarized prefix")
	}
}

func TestHandoffFileListRespectsHardBudget(t *testing.T) {
	path := strings.Repeat("a/", 300) + "file.txt"
	h := append([]model.Message{submission("Keep this task.")}, fileExchange("read", path)...)
	c := prompt.Compactor{Force: true, BudgetTokens: 60}
	var request model.Call
	m := summaryModel{input: &request, response: trialSummary("Done.")}
	out, err := c.Fit(t.Context(), m, "", h, nil)
	if err != nil || len(out) != 2 || !strings.Contains(windowText(out), "File paths omitted") || !slices.Equal(out[1].Metadata.ReadFiles, []string{path}) {
		t.Fatal("file list should yield to the active task and remain in metadata", err)
	}
	size, err := prompt.Measure("", out, nil)
	if err != nil || size.Tokens > c.BudgetTokens {
		t.Fatal(size, err)
	}
	c.BudgetTokens = 0
	out, err = c.Fit(t.Context(), recordingSummaryModel{generate: func(model.Call) (*model.Response, error) {
		t.Fatal("repeated compaction requested another summary")
		return nil, nil
	}}, "", out, nil)
	if err != nil || !strings.Contains(windowText(out), path) || strings.Contains(windowText(request.Prompt), "File paths omitted") {
		t.Fatal("saved file list was lost", err)
	}
}
