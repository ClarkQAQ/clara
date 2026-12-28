package core

import (
	"context"
	"slices"
	"testing"

	"clara/pkg/model"
)

func TestToolGroupsHostParity(t *testing.T) {
	for _, path := range []string{"generate", "stream", "session"} {
		t.Run(path, func(t *testing.T) {
			language := &scriptModel{}
			hits := 0
			disabled := model.NewAgentTool("clara__terminal__open", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
				hits++
				return model.NewTextResponse("unexpected"), nil
			})
			language.steps = []ToolCallContent{
				scriptCall("inspect", `const entry=ALL_TOOLS.find(t=>t.name==="read"); return [entry.group,entry.direct,entry.inputSchema.type,ALL_TOOLS.length,typeof (await describeTool("clara__terminal__open")),(await api()).includes("clara__terminal")]`),
				{ToolName: "clara__terminal__open", ToolCallID: "forged", Input: "{}"},
			}
			engine := NewAgent(language, WithTools(disabled, scriptProbe("read"), scriptProbe("message_search")))
			groups := ToolGroups{"terminal": false, "context": false}
			ctx := t.Context()
			var err error
			call := AgentStreamCall{Prompt: "inspect", ToolGroups: groups}
			switch path {
			case "generate":
				_, err = engine.Generate(ctx, AgentCall{Prompt: call.Prompt, ToolGroups: groups})
			case "stream":
				_, err = engine.Stream(ctx, call)
			case "session":
				session, openErr := NewSession(ctx, engine, NewMemoryStore())
				if openErr != nil {
					t.Fatal(openErr)
				}
				run, startErr := session.Start(ctx, call)
				if startErr != nil {
					t.Fatal(startErr)
				}
				_, err = run.Wait(ctx)
			}
			if err != nil || hits != 0 || len(language.calls) != 3 {
				t.Fatalf("%v hits=%d requests=%d", err, hits, len(language.calls))
			}
			for _, request := range language.calls {
				assertToolNames(t, request.Tools, "codemode", "read")
				assertToolNames(t, request.ScriptTools, "read")
			}
			scriptResult(t, language.calls[1].Prompt, `["coding",true,"object",1,"undefined",false]`)
		})
	}
}

func TestToolGroupsDirectOnly(t *testing.T) {
	for _, tc := range []struct {
		groups ToolGroups
		names  []string
	}{
		{ToolGroups{"codemode": false}, []string{"bash", "handoff", "reply"}},
		{ToolGroups{"codemode": false, "context": false}, []string{"bash", "reply"}},
		{ToolGroups{"codemode": false, "coding": false}, []string{"reply"}},
	} {
		tools := []AgentTool{scriptProbe("reply"), scriptProbe("bash"), scriptProbe("spawn_agent"), scriptProbe("mcp__git__push"), scriptProbe("update_plan")}
		language := &scriptModel{}
		_, err := NewAgent(language, WithTools(tools...)).Stream(t.Context(), AgentStreamCall{Prompt: "t", PrepareStep: func(ctx context.Context, step PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
			return ctx, PrepareStepResult{ToolGroups: tc.groups, Tools: tools}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		assertToolNames(t, language.calls[0].Tools, tc.names...)
		assertToolNames(t, language.calls[0].ScriptTools)
		var definitions []string
		for _, info := range ScriptDefinitions(tools, true, tc.groups) {
			definitions = append(definitions, info.Name)
		}
		if !slices.Equal(definitions, tc.names) {
			t.Fatal(definitions)
		}
	}
}
