package core

import (
	"encoding/json"
	"testing"
)

func TestLegacyToolGroupChoicesDoNotRestrictCatalog(t *testing.T) {
	legacy := []byte(`{"prompt":"inspect","tool_groups":{"codemode":false,"terminal":false,"context":false,"coding":false}}`)
	for _, path := range []string{"generate", "stream", "session"} {
		t.Run(path, func(t *testing.T) {
			language := &scriptModel{steps: []ToolCallContent{scriptCall("inspect", `
				const entry = ALL_TOOLS.find(t => t.name === "read")
				const terminal = ALL_TOOLS.find(t => t.name === "clara__terminal__open")
				return [entry.group, entry.direct, terminal.group, terminal.direct,
					(await api()).includes("clara__terminal"), await tools.clara__terminal__open({})]
			`)}}
			engine := NewAgent(language, WithTools(scriptProbe("clara__terminal__open"), scriptProbe("read"), scriptProbe("clara__context__list")))
			ctx := t.Context()
			var call AgentStreamCall
			if err := json.Unmarshal(legacy, &call); err != nil {
				t.Fatal(err)
			}
			var err error
			switch path {
			case "generate":
				var generate AgentCall
				if err := json.Unmarshal(legacy, &generate); err != nil {
					t.Fatal(err)
				}
				_, err = engine.Generate(ctx, generate)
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
			if err != nil || len(language.calls) != 2 {
				t.Fatalf("%v requests=%d", err, len(language.calls))
			}
			for _, request := range language.calls {
				assertToolNames(t, request.Tools, "codemode", "handoff", "read")
				assertToolNames(t, request.ScriptTools, "clara__context__list", "clara__terminal__open", "read")
			}
			scriptResult(t, language.calls[1].Prompt, `["coding",true,"terminal",false,true,"probe"]`)
		})
	}
}
