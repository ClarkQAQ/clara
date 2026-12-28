package demo

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"clara/examples/internal/host"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/fs"
)

func TestLocalWorkspaceUsesLogicalPaths(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	config, err := host.Local(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.FS.MkdirAll(ctx, "/nested", 0o755); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[fs.Path]string{
		"/main.go":          "package main",
		"/AGENTS.md":        "Follow the root rules.",
		"/nested/AGENTS.md": "Follow the nested rules.",
	} {
		if _, err := config.FS.WriteFile(ctx, path, []byte(contents), fs.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	config.Model = Model{Reply: func(_ context.Context, call model.Call) (model.Response, error) {
		var state strings.Builder
		for _, message := range call.Prompt {
			if message.Metadata == nil || message.Metadata.Kind != "context" {
				continue
			}
			for _, part := range message.Content {
				if text, ok := model.AsMessagePart[model.TextPart](part); ok {
					state.WriteString(text.Text)
				}
			}
		}
		if !strings.Contains(state.String(), "<codemode>") || !strings.Contains(state.String(), "workspace root in file tools is /") ||
			!strings.Contains(state.String(), "Follow the root rules.") || strings.Contains(state.String(), root) {
			return model.Response{}, fmt.Errorf("unexpected workspace context: %s", state.String())
		}
		return ScriptThenText(`
const [list, rules, future] = await Promise.all([
  tools.list({path:"/"}),
  tools.fs_instructions({path:"/nested"}),
  tools.fs_instructions({path:"/nested/future.go"})
])
if (future !== rules) throw Error("New files must inherit the directory rules.")
return {list, rules}`)(ctx, call)
	}}
	conversation, err := host.Open(ctx, config, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conversation.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	call := conversation.Call(prompt.Execute)
	call.Prompt = "List the workspace and find its nested rules."
	call.StopWhen = []core.StopCondition{core.StepCountIs(1)}
	run, err := conversation.Session.Start(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	items := result.Steps[0].Content.ToolResults()
	if len(items) != 1 || items[0].ToolName != "codemode" {
		t.Fatalf("unexpected tool results: %+v", items)
	}
	output := toolOutput(items[0].Result)
	if !strings.Contains(output, "/main.go") ||
		!strings.Contains(output, "Follow the root rules.") ||
		!strings.Contains(output, "Follow the nested rules.") {
		t.Fatalf("unexpected workspace result: %s", output)
	}
}
