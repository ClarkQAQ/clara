package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"clara/examples/internal/host"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/local"
)

func CodingLoop(ctx context.Context, output io.Writer) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	parent, err := local.New(os.TempDir())
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent.Root(), "clara-core-coding-")
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, parent.Remove(context.Background(), fs.Path("/"+filepath.Base(dir)), fs.RemoveOptions{Recursive: true}))
	}()
	config, err := host.Local(dir)
	if err != nil {
		return err
	}
	for name, source := range map[fs.Path]string{
		"/go.mod":       "module example.test/calculator\n\ngo 1.27.0\n",
		"/calc.go":      "package calculator\n\nfunc Add(a, b int) int { return a - b }\n",
		"/calc_test.go": "package calculator\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(2,3) != 5 { t.Fatal(\"incorrect sum\") } }\n",
	} {
		if _, err := config.FS.WriteFile(ctx, name, []byte(source), fs.WriteOptions{Mode: 0o644}); err != nil {
			return err
		}
	}
	config.Model = Model{Reply: codingReply}
	conversation, err := host.Open(ctx, config, "")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conversation.Close(context.Background())) }()
	run, err := conversation.Start(ctx, prompt.Execute, "Find and fix the failing calculation test.")
	if err != nil {
		return err
	}
	for cursor := uint64(0); ; {
		event, err := conversation.Session.NextEvent(ctx, cursor)
		if err != nil {
			return err
		}
		cursor = event.Sequence
		switch event.Kind {
		case "tool.call":
			var call model.ToolCallContent
			if err := json.Unmarshal(event.Data, &call); err != nil {
				return err
			}
			fmt.Fprintf(output, "> %s %s\n", call.ToolName, call.Input)
		case "tool.result":
			var result model.ToolResultContent
			if err := json.Unmarshal(event.Data, &result); err != nil {
				return err
			}
			fmt.Fprintln(output, toolOutput(result.Result))
		case "run.completed", "run.failed", "run.cancelled":
			result, err := run.Wait(ctx)
			if err == nil {
				fmt.Fprintln(output, result.Response.Content.Text())
			}
			return err
		}
	}
}

func toolOutput(value model.ToolResultOutputContent) string {
	if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](value); ok {
		return text.Text
	}
	if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](value); ok {
		return failure.Error.Error()
	}
	return ""
}

func codingReply(_ context.Context, call model.Call) (model.Response, error) {
	var outputs []string
	for _, msg := range call.Prompt {
		for _, part := range msg.Content {
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				outputs = append(outputs, toolOutput(result.Output))
			}
		}
	}
	var tool string
	var input map[string]any
	switch len(outputs) {
	case 0, 5:
		tool, input = "exec_command", map[string]any{"command": "go test ./...", "yield_time_ms": 30000}
	case 1:
		if !strings.Contains(outputs[0], "incorrect sum") {
			return model.Response{}, errors.New("expected the fixture test to fail")
		}
		tool, input = "grep", map[string]any{"query": "return a - b"}
	case 2:
		if !strings.Contains(outputs[1], "calc.go") {
			return model.Response{}, errors.New("expected grep to find calc.go")
		}
		tool, input = "read", map[string]any{"path": "calc.go", "anchored": true}
	case 3:
		header, _, _ := strings.Cut(outputs[2], "\n")
		if !strings.HasPrefix(header, "[/calc.go#") {
			return model.Response{}, errors.New("expected an anchored snapshot")
		}
		tool, input = "edit", map[string]any{"input": header + "\nPUT 3.=3:\n+func Add(a, b int) int { return a + b }"}
	case 4:
		header, _, _ := strings.Cut(outputs[3], "\n")
		if !strings.HasPrefix(header, "[/calc.go#") || !strings.Contains(outputs[3], "\n3:func Add(a, b int) int { return a + b }") {
			return model.Response{}, errors.New("expected an edit result with the updated anchor")
		}
		tool, input = "edit", map[string]any{"input": header + "\nPUT 3.=3:\n+func Add(a, b int) int {\n+\treturn a + b\n+}"}
	case 6:
		if !strings.Contains(outputs[5], "exit_code: 0") {
			return model.Response{}, errors.New("the test did not pass after the edits")
		}
		return Text("Fixed Add in calc.go. go test ./... passed."), nil
	default:
		return model.Response{}, errors.New("unexpected coding fixture step")
	}
	body, err := json.Marshal(input)
	if err != nil {
		return model.Response{}, err
	}
	return model.Response{Content: model.ResponseContent{model.ToolCallContent{
		ToolCallID: fmt.Sprintf("demo_%d", len(outputs)+1), ToolName: tool, Input: string(body),
	}}, FinishReason: model.FinishReasonToolCalls}, nil
}
