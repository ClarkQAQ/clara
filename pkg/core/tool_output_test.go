package core

import (
	"context"
	"strings"
	"testing"

	"clara/pkg/model"
)

func TestToolOutputIsAttachedToInvocationOnly(t *testing.T) {
	for _, mode := range []string{"generate", "stream", "session"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			m := &scriptModel{steps: []ToolCallContent{
				{ToolName: "bash", ToolCallID: "shell", Input: "{}"},
				scriptCall("one", `await tools.lookup({}); await tools.bash({}); return 17`),
			}}
			shell := model.NewAgentTool("bash", "test", func(ctx context.Context, _ struct{}, _ ToolCall) (ToolResponse, error) {
				if err := EmitToolOutput(ctx, 0, "界"); err != nil {
					return ToolResponse{}, err
				}
				return model.NewTextResponse("ok"), EmitToolOutput(ctx, 3, "private-output")
			})
			engine := NewAgent(m, WithTools(shell, scriptProbe("lookup")))
			var calls []ToolCallContent
			onCall := func(call ToolCallContent) error { calls = append(calls, call); return nil }
			var output strings.Builder
			onOutput := func(id string, offset int64, text string) error {
				if calls[len(calls)-1].ToolCallID != id || (offset == 0) != (text == "界") {
					t.Errorf("unexpected output %s %d", id, offset)
				}
				output.WriteString(text)
				return nil
			}
			call := AgentStreamCall{Prompt: "hello", OnToolCall: onCall, OnToolOutput: onOutput}
			var err error
			switch mode {
			case "stream":
				_, err = engine.Stream(ctx, call)
			case "generate":
				_, err = engine.Generate(ctx, AgentCall{Prompt: "hello", OnToolCall: onCall, OnToolOutput: onOutput})
			case "session":
				s, e := NewSession(ctx, engine, NewMemoryStore())
				if e != nil {
					t.Fatal(e)
				}
				run, e := s.Start(ctx, call)
				if e != nil {
					t.Fatal(e)
				}
				_, err = run.Wait(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(calls) != 4 || calls[0].ParentToolCallID != "" || calls[1].ScriptID == "" || output.String() != "界private-output界private-output" {
				t.Fatalf("calls %+v, output %q", calls, output.String())
			}
			for _, c := range calls[2:] {
				if c.ParentToolCallID != "one" || c.ScriptID != calls[1].ScriptID {
					t.Fatalf("unlinked %+v", calls)
				}
			}
			scriptResult(t, m.calls[2].Prompt, "17")
			if strings.Contains(string(scriptJSON(m.calls[2].Prompt)), "private-output") {
				t.Fatal("output was included in model history")
			}
		})
	}
}

func TestScriptOutputReferenceTracksWholeText(t *testing.T) {
	full := strings.Repeat("界", 800)
	for _, tc := range []struct {
		name, options string
		limit         int
		failed        bool
	}{
		{"inline", "", len(full), false},
		{"bytes", "", len(full) - 1, false},
		{"tokens", "// @options: {\"max_output_tokens\": 2}\n", len(full), false},
		{"unavailable", "", 256, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &outputFixture{contents: map[string]string{}}
			limits := ToolLimits{Store: store, OutputBytes: tc.limit}
			if tc.failed {
				limits.Store = unavailableOutputStore{}
			}
			provider := &scriptModel{steps: []ToolCallContent{scriptCall("script", tc.options+`return "界".repeat(800)`)}}
			var meta ScriptMetadata
			_, err := NewAgent(provider, WithTools(scriptProbe("lookup"))).Stream(WithToolLimits(t.Context(), limits), AgentStreamCall{Prompt: "test", OnToolResult: func(result ToolResultContent) error {
				meta = ScriptDetails(result.ClientMetadata)
				return nil
			}})
			if err != nil || !meta.Complete || meta.OutputIncomplete != tc.failed {
				t.Fatalf("metadata %+v: %v", meta, err)
			}
			if tc.name == "inline" || tc.failed {
				if len(store.contents) != 0 || meta.OutputRef != "" {
					t.Fatalf("unexpected stored output %+v", meta)
				}
				return
			}
			if len(store.contents) != 1 || store.contents[meta.OutputRef] != full || meta.OutputBytes != int64(len(full)) {
				t.Fatalf("stored=%d metadata=%+v", len(store.contents), meta)
			}
			scriptResult(t, provider.calls[1].Prompt, "read_output")
		})
	}
}
