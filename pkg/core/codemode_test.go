package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"clara/pkg/codemode"
	"clara/pkg/model"
)

type scriptModel struct {
	model.LanguageModel
	calls []model.Call
	steps []ToolCallContent
}

func (m *scriptModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	response, err := m.Generate(ctx, call)
	return responseStream(response), err
}

func (m *scriptModel) Generate(_ context.Context, call model.Call) (*model.Response, error) {
	m.calls = append(m.calls, call)
	if len(m.steps) == 0 {
		return &Response{FinishReason: FinishReasonStop, Content: model.ResponseContent{model.TextContent{Text: "done"}}}, nil
	}
	item := m.steps[0]
	m.steps = m.steps[1:]
	return &Response{FinishReason: FinishReasonToolCalls, Content: model.ResponseContent{item}}, nil
}

func scriptCall(id, source string) ToolCallContent {
	return ToolCallContent{ToolName: "codemode", ToolCallID: id, Input: source}
}

func scriptResult(t *testing.T, messages []Message, want string) {
	t.Helper()
	for i := len(messages) - 1; i >= 0; i-- {
		for _, p := range messages[i].Content {
			r, ok := model.AsMessagePart[ToolResultPart](p)
			if !ok {
				continue
			}
			value, ok := model.AsToolResultOutputType[ToolResultOutputContentText](r.Output)
			if !ok || !strings.Contains(value.Text, want) {
				t.Fatalf("want %q in script result, got %+v", want, r.Output)
			}
			return
		}
	}
	t.Fatal("no script result")
}

func scriptProbe(name string) AgentTool {
	return model.NewAgentTool(name, "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		return model.NewTextResponse("probe"), nil
	})
}

func TestCodeModeContractAndHandoff(t *testing.T) {
	language := &scriptModel{steps: []ToolCallContent{
		scriptCall("one", `store("n", 9); return await tools.lookup({})`),
		{ToolName: "handoff", ToolCallID: "two", Input: `{"text":"fresh target"}`},
		scriptCall("three", `{"code":"return load('n')"}`),
	}}
	engine := NewAgent(language, WithTools(scriptProbe("edit"), scriptProbe("read"), scriptProbe("view"), scriptProbe("write"), scriptProbe("shell"), scriptProbe("lookup")))
	var nested int
	result, err := engine.Stream(t.Context(), AgentStreamCall{Messages: []Message{NewDeveloperMessage("host policy"), NewUserMessage("private history")}, AuthorizeTool: func(_ context.Context, _ ToolInfo, c ToolCall) error {
		if c.Name != "lookup" || c.ID != "one/c1" {
			return fmt.Errorf("unexpected call %v", c)
		}
		nested++
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 4 || nested != 1 {
		t.Fatalf("calls=%d nested=%d", len(language.calls), nested)
	}
	var names []string
	for _, v := range language.calls[0].Tools {
		names = append(names, v.GetName())
	}
	if !slices.Equal(names, []string{"codemode", "edit", "handoff", "read", "shell", "view", "write"}) {
		t.Fatal(names)
	}
	if raw := string(scriptJSON(language.calls[0])); strings.Contains(raw, "lookup") {
		t.Fatal("hidden tool serialized as a declaration")
	}
	scriptResult(t, language.calls[1].Prompt, "probe")
	fresh := string(scriptJSON(language.calls[2].Prompt))
	if !strings.Contains(fresh, "host policy") || !strings.Contains(fresh, "fresh target") || strings.Contains(fresh, "private history") || !strings.Contains(string(scriptJSON(result.Messages)), "private history") {
		t.Fatal(fresh)
	}
	scriptResult(t, language.calls[3].Prompt, "9")
}

func TestCodeModeQuestionContinuesAfterReopen(t *testing.T) {
	var writes, questions atomic.Int32
	write := model.NewAgentTool("write", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		writes.Add(1)
		return model.NewTextResponse("written"), nil
	})
	question := model.NewAgentTool("clara__question__ask", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		questions.Add(1)
		r := model.NewTextResponse(`{"status":"posted","question_id":"q"}`)
		r.StopTurn = true
		return r, nil
	})
	m := &scriptModel{steps: []ToolCallContent{scriptCall("wait", `await tools.write({}); const x=await tools.clara__question__ask({}); return x[0].answer`)}}
	engine := NewAgent(m, WithTools(write, question))
	ctx := t.Context()
	store := NewMemoryStore()
	first, err := NewSession(ctx, engine, store)
	if err != nil {
		t.Fatal(err)
	}
	run, err := first.Start(ctx, AgentStreamCall{Prompt: "start"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	second, err := OpenSession(ctx, engine, store, first.ID())
	if err != nil {
		t.Fatal(err)
	}
	answer := scriptAnswers("q")
	run, err = second.Start(ctx, AgentStreamCall{Messages: []Message{answer}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if writes.Load() != 1 || questions.Load() != 1 || len(m.calls) != 2 {
		t.Fatalf("writes %d questions %d model %d", writes.Load(), questions.Load(), len(m.calls))
	}
	scriptResult(t, m.calls[1].Prompt, "confirmed")
}

func TestCodeModeResumeUsesReceipts(t *testing.T) {
	language := &scriptModel{steps: []ToolCallContent{scriptCall("reports", `for(let i=1;i<=10;++i) await tools.write({i});return "finished"`)}}
	var actual []int
	type number struct {
		I int `json:"i"`
	}
	item := model.NewAgentTool("write", "test", func(_ context.Context, in number, _ ToolCall) (ToolResponse, error) {
		actual = append(actual, in.I)
		return model.NewTextResponse("written"), nil
	})
	engine := NewAgent(language, WithTools(item))
	ctx := t.Context()
	var saved json.RawMessage
	mode := &CodeMode{Save: func(_ context.Context, raw json.RawMessage) error {
		var state scriptRun
		if err := json.Unmarshal(raw, &state); err != nil {
			return err
		}
		if len(state.Journal.Deliveries) == 6 && saved == nil {
			saved = slices.Clone(raw)
		}
		return nil
	}}
	if _, err := engine.Stream(ctx, AgentStreamCall{Prompt: "test", CodeMode: mode}); err != nil {
		t.Fatal(err)
	}
	if len(actual) != 10 || saved == nil {
		t.Fatal(actual)
	}
	actual = nil
	store := NewMemoryStore()
	err := store.Save(ctx, State{ID: "restored", Revision: 1, ActiveRun: "turn", Script: saved, Messages: []Message{NewUserMessage("test")}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := OpenSession(ctx, engine, store, "restored")
	if err != nil {
		t.Fatal(err)
	}
	run, err := session.ResumeScript(ctx, AgentStreamCall{})
	if err != nil || run == nil {
		t.Fatal(err)
	}
	if _, err = run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(actual, []int{7, 8, 9, 10}) {
		t.Fatalf("resumed writes %v", actual)
	}
	scriptResult(t, session.Messages(), "finished")
}

func TestCodeModeFileOperations(t *testing.T) {
	for _, name := range []string{"mkdir", "move", "copy", "remove"} {
		if ScriptNamespace("clara__library__"+name) != "clara__library" {
			t.Fatalf("missing file operation %q", name)
		}
	}
}

func TestCodeModeShellHistoryDoesNotReplay(t *testing.T) {
	var starts atomic.Int32
	item := model.NewAgentTool("shell", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		starts.Add(1)
		return model.NewTextResponse("ran"), nil
	})
	language := &scriptModel{steps: []ToolCallContent{
		scriptCall("legacy", `try { await tools.bash({}); return "ran" } catch { return "unavailable" }`),
	}}
	engine := NewAgent(language, WithTools(item))
	if _, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "test"}); err != nil {
		t.Fatal(err)
	}
	scriptResult(t, language.calls[1].Prompt, "unavailable")

	saved := scriptRun{ID: "previous"}
	_, err := codemode.Run(t.Context(), codemode.Options{
		ID: "command", Code: `return await tools.bash({})`, Journal: &saved.Journal,
		Tools: []codemode.Tool{{Name: "bash", Direct: true}},
		Call: func(context.Context, string, string, json.RawMessage) (any, error) {
			return nil, codemode.ErrUncertain
		},
	})
	if !errors.Is(err, codemode.ErrUncertain) || len(saved.Journal.Calls) != 1 {
		t.Fatalf("failed to prepare legacy journal: %v", err)
	}
	resume := func() error {
		_, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "resume", CodeMode: &CodeMode{Pending: scriptJSON(saved)}})
		return err
	}
	if err := resume(); !errors.Is(err, ErrScriptInterrupted) || starts.Load() != 0 {
		t.Fatalf("unknown command: %v, starts %d", err, starts.Load())
	}
	key := saved.Journal.Calls[0].ID
	saved.Receipts = map[string]ScriptReceipt{key: {ID: key, Name: "bash", Text: "Exit 0\n"}}
	saved.Values = map[string]json.RawMessage{key: json.RawMessage(`{"output":"recorded","exitCode":0}`)}
	if err := resume(); err != nil || starts.Load() != 0 {
		t.Fatalf("receipt recovery: %v, starts %d", err, starts.Load())
	}
	scriptResult(t, language.calls[len(language.calls)-1].Prompt, "recorded")
}

func TestCodeModeDoesNotAdvancePastUnknownReceipt(t *testing.T) {
	var starts atomic.Int32
	item := model.NewAgentTool("write", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		starts.Add(1)
		return model.NewTextResponse("written"), nil
	})
	language := &scriptModel{steps: []ToolCallContent{scriptCall("uncertain", `await tools.write({});await tools.write({})`)}}
	engine := NewAgent(language, WithTools(item))
	var saved json.RawMessage
	mode := &CodeMode{Save: func(_ context.Context, raw json.RawMessage) error {
		var run scriptRun
		if err := json.Unmarshal(raw, &run); err != nil {
			return err
		}
		if len(run.Journal.Calls) == 1 && run.Journal.Calls[0].Status == "running" && len(run.Receipts) == 0 {
			saved = slices.Clone(raw)
		}
		if len(run.Receipts) > 0 {
			return fmt.Errorf("save unavailable")
		}
		return nil
	}}
	_, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "write twice", CodeMode: mode})
	if !errors.Is(err, ErrScriptInterrupted) || starts.Load() != 1 || saved == nil {
		t.Fatalf("save failure: %v, starts %d", err, starts.Load())
	}
	_, err = engine.Stream(t.Context(), AgentStreamCall{Prompt: "recover", CodeMode: &CodeMode{Pending: saved}})
	if !errors.Is(err, ErrScriptInterrupted) || starts.Load() != 1 || len(language.calls) != 1 {
		t.Fatalf("unsafe retry: %v, starts %d requests %d", err, starts.Load(), len(language.calls))
	}
}

func TestCodeModeRollsBackFailedWritesAndIsolatesBranches(t *testing.T) {
	language := &scriptModel{steps: []ToolCallContent{
		scriptCall("first", `store("saved", "original")`),
		scriptCall("second", `store("saved", "failed"); throw Error("stop")`),
		scriptCall("check", `return load("saved")`),
	}}
	engine := NewAgent(language, WithTools(scriptProbe("read")))
	result, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "store"})
	if err != nil {
		t.Fatal(err)
	}
	scriptResult(t, result.Messages, "original")
	prefix := NewUserMessage("Compacted history")
	script, err := ScriptCheckpoint(result.Messages)
	if err != nil {
		t.Fatal(err)
	}
	prefix.Metadata = &model.MessageMetadata{Kind: "handoff", ScriptState: script}
	for _, branch := range []string{"left", "right"} {
		language.steps = []ToolCallContent{scriptCall("branch", `const previous=load("saved");store("saved","`+branch+`");return previous`)}
		r, err := engine.Stream(t.Context(), AgentStreamCall{Messages: []Message{prefix, NewUserMessage(branch)}})
		if err != nil {
			t.Fatal(err)
		}
		scriptResult(t, r.Messages, "original")
		state, err := scriptHistory(r.Messages)
		if err != nil {
			t.Fatal(err)
		}
		if string(state.Store["saved"]) != strconv.Quote(branch) {
			t.Errorf("branch %s not committed", branch)
		}
	}
}

func scriptAnswers(sources ...string) Message {
	var replies []map[string]string
	for _, src := range sources {
		id := string(scriptJSON([]any{"clara__question__ask", src, 0}))
		replies = append(replies, map[string]string{"questionItemId": id, "answer": "confirmed " + src})
	}
	answer := NewUserMessage("<send_user_message_question_reply>\n" + string(scriptJSON(replies)) + "\n</send_user_message_question_reply>")
	answer.Metadata = &model.MessageMetadata{QuestionID: sources[0]}
	return answer
}

func TestCodeModeOnlyResumesMatchingQuestions(t *testing.T) {
	type input struct {
		ID string `json:"id"`
	}
	question := model.NewAgentTool("clara__question__ask", "test", func(_ context.Context, in input, _ ToolCall) (ToolResponse, error) {
		r := model.NewTextResponse(fmt.Sprintf(`{"status":"posted","question_id":%q}`, in.ID))
		r.StopTurn = true
		return r, nil
	})
	m := &scriptModel{steps: []ToolCallContent{
		scriptCall("same", `await tools.clara__question__ask({id:"skipped"}); throw Error("unexpected resume")`),
		scriptCall("same", `const replies = await Promise.all(["a","b","c"].map(id => tools.clara__question__ask({id})))
return replies.map(items=>items.map(item=>item.answer).join(",")).join("/")`),
	}}
	engine := NewAgent(m, WithTools(question))
	var history []Message
	for _, input := range []Message{NewUserMessage("first"), NewUserMessage("next"), scriptAnswers("c", "a")} {
		r, err := engine.Stream(t.Context(), AgentStreamCall{Messages: append(history, input)})
		if err != nil {
			t.Fatal(err)
		}
		history = r.Messages
	}
	if len(m.calls) != 3 {
		t.Fatalf("model called %d times", len(m.calls))
	}
	scriptResult(t, m.calls[2].Prompt, "confirmed a//confirmed c")
	state, err := scriptHistory(history)
	if err != nil {
		t.Fatal(err)
	}
	waits := state.Waits
	if len(waits) != 1 || waits[0].Sources["skipped"] == "" || len(waits[0].Answers) != 0 {
		t.Fatal("skipped script consumed an unrelated reply")
	}
}

func TestCodeModeToolErrorCarriesOutput(t *testing.T) {
	language := &scriptModel{steps: []ToolCallContent{scriptCall("error", `try {await tools.inspect({})} catch(e){return e.structuredOutput}`)}}
	item := model.NewAgentTool("inspect", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		return NewTextErrorResponse("inspection failed"), nil
	})
	engine := NewAgent(language, WithTools(item))
	_, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "inspect"})
	if err != nil {
		t.Fatal(err)
	}
	scriptResult(t, language.calls[1].Prompt, "inspection failed")
}

func TestCodeModeSchemaLessToolError(t *testing.T) {
	language := &scriptModel{steps: []ToolCallContent{scriptCall("error", `try {await tools.inspect({})} catch(e){return e.structuredOutput.structuredContent.reason}`)}}
	item := model.NewAgentTool("inspect", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		r := NewTextErrorResponse("inspection failed")
		r.ScriptValue = json.RawMessage(`{"isError":true,"structuredContent":{"reason":"unknown document"}}`)
		return r, nil
	})
	if _, err := NewAgent(language, WithTools(item)).Stream(t.Context(), AgentStreamCall{Prompt: "inspect"}); err != nil {
		t.Fatal(err)
	}
	scriptResult(t, language.calls[1].Prompt, "unknown document")
}

type scriptStructuredTool struct{ AgentTool }

func (t scriptStructuredTool) Info() ToolInfo {
	info := t.AgentTool.Info()
	info.OutputSchema = json.RawMessage(`{"type":"object"}`)
	return info
}

func TestCodeModeStructuredFailureResolvesAfterRecovery(t *testing.T) {
	var calls atomic.Int32
	item := scriptStructuredTool{model.NewAgentTool("mcp__repo__inspect", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		calls.Add(1)
		r := NewTextErrorResponse("inspection failed")
		r.ScriptValue = json.RawMessage(`{"isError":true,"structuredContent":{"reason":"unknown document"}}`)
		return r, nil
	})}
	language := &scriptModel{steps: []ToolCallContent{scriptCall("inspect", `const r = await tools.mcp__repo__inspect({}); if (r.isError) return r.structuredContent.reason`)}}
	var pending json.RawMessage
	mode := &CodeMode{Save: func(_ context.Context, b json.RawMessage) error {
		var run scriptRun
		if err := json.Unmarshal(b, &run); err != nil {
			return err
		}
		if len(run.Values) == 1 && len(run.Journal.Deliveries) == 0 {
			pending = slices.Clone(b)
		}
		return nil
	}}
	engine := NewAgent(language, WithTools(item))
	if _, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "inspect", CodeMode: mode}); err != nil || pending == nil {
		t.Fatalf("execution: %v, pending %s", err, pending)
	}
	scriptResult(t, language.calls[1].Prompt, "unknown document")
	if _, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "recover", CodeMode: &CodeMode{Pending: pending}}); err != nil || calls.Load() != 1 {
		t.Fatalf("recovery: %v, calls %d", err, calls.Load())
	}
	scriptResult(t, language.calls[2].Prompt, "unknown document")
}

func TestCodeModeUncertainTerminalReconciled(t *testing.T) {
	var attempts atomic.Int32
	item := model.NewAgentTool("clara__terminal__send", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		if attempts.Add(1) == 1 {
			return ToolResponse{}, codemode.ErrUncertain
		}
		return model.NewTextResponse("already sent"), nil
	})
	language := &scriptModel{steps: []ToolCallContent{scriptCall("uncertain", `return await tools.clara__terminal__send({})`)}}
	engine := NewAgent(language, WithTools(item))
	var pending json.RawMessage
	_, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "send", OnToolResult: func(r ToolResultContent) error {
		if r.ToolName == "codemode" {
			pending = ScriptDetails(r.ClientMetadata).Blocked
		}
		return nil
	}})
	if !errors.Is(err, ErrScriptInterrupted) || pending == nil || len(SavedScriptReceipts(pending)) != 0 {
		t.Fatalf("unconfirmed input produced a receipt: %v, %s", err, pending)
	}
	if _, err := engine.Stream(t.Context(), AgentStreamCall{Prompt: "recover", CodeMode: &CodeMode{Pending: pending}}); err != nil || attempts.Load() != 2 {
		t.Fatalf("reconciliation: %v, attempts %d", err, attempts.Load())
	}
	scriptResult(t, language.calls[1].Prompt, "already sent")
}

func TestCodeModeDirectCallDiagnostic(t *testing.T) {
	tools := (&CodeMode{}).tools(nil, []AgentTool{scriptProbe("lookup-issue"), scriptProbe("read")}, AgentStreamCall{}, false)
	a := new(agent)
	for _, tc := range []struct{ name, want string }{
		{"lookup-issue", "await tools.lookup_issue(args)"},
		{"unavailable", "tool not found"},
		{"read", ""},
	} {
		err := a.validateToolCall(ToolCallContent{ToolName: tc.name, Input: "{}"}, tools)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestCodeModeDiscoveryFollowsGrants(t *testing.T) {
	for _, full := range []bool{false, true} {
		tools := []AgentTool{scriptProbe("clara__model__list"), scriptProbe("clara__subagent__send"), scriptProbe("clara__terminal__capture"), scriptProbe("clara__terminal__list")}
		want := "messages and capture only"
		if full {
			tools = append(tools, scriptProbe("clara__subagent__spawn"), scriptProbe("clara__terminal__open"), scriptProbe("clara__terminal__send"))
			want = "spawn and open"
		}
		language := &scriptModel{steps: []ToolCallContent{scriptCall("discovery", `
			const host = await api("clara__model")
			if (!host.includes("tools.clara__model__list(") || host.includes("clara__terminal")) return host
			if (tools.clara.model.list !== tools.clara__model__list || tools.clara.terminal.capture !== tools.clara__terminal__capture) throw Error("clara namespace collision")
			for (const t of ALL_TOOLS.filter(t => t.name.startsWith("clara__"))) {
				if (t.direct || t.namespace !== "clara__" + t.group || !t.name.startsWith(t.namespace + "__")) throw Error(JSON.stringify(t))
			}
			const docs = await api("clara__subagent", "clara__terminal")
			if (docs !== await api("subagents", "terminals")) throw Error("namespace lookup")
			if (!docs.includes("agent names") || !docs.includes("Capture inspects")) return docs
			const details = ["once:true", "wait:true", "context:'fork'", "opening a new one", "Send keys"]
			if (details.every(s => docs.includes(s))) return "spawn and open"
			if (!details.some(s => docs.includes(s))) return "messages and capture only"
			return docs
		`)}}
		_, err := NewAgent(language, WithTools(tools...)).Stream(t.Context(), AgentStreamCall{
			Messages: []Message{NewUserMessage("inspect")},
		})
		if err != nil || len(language.calls) != 2 {
			t.Fatalf("calls=%d, error=%v", len(language.calls), err)
		}
		scriptResult(t, language.calls[1].Prompt, want)
	}
}

func TestGenerateRunsScriptWithSelectedTools(t *testing.T) {
	m := &scriptModel{steps: []ToolCallContent{scriptCall("run", `return await tools.lookup({})`)}}
	engine := NewAgent(m, WithTools(scriptProbe("read"), scriptProbe("lookup"), scriptProbe("write")),
		WithProviderDefinedTools(ProviderDefinedTool{ID: "clara__web__search", Name: "clara__web__search"}))
	result, err := engine.Generate(t.Context(), AgentCall{
		Prompt: "find", ActiveTools: []string{"lookup", "read"},
		StopWhen: []StopCondition{HasToolCall("lookup")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != 1 || HasToolCall("read")(result.Steps) {
		t.Fatal("expected only lookup to trigger the stop condition")
	}
	assertToolNames(t, m.calls[0].Tools, "codemode", "handoff", "read")
	assertToolNames(t, m.calls[0].ScriptTools, "lookup", "read")
	scriptResult(t, result.Messages, "probe")
}

func assertToolNames(t *testing.T, items []Tool, want ...string) {
	t.Helper()
	var names []string
	for _, item := range items {
		names = append(names, item.GetName())
	}
	if !slices.Equal(names, want) {
		t.Fatalf("tool names %v, want %v", names, want)
	}
}

func TestStepToolSelectionMatchesCodeModeDefinitions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		step  PrepareStepResult
		want  []string
		local []string
	}{
		{"empty", PrepareStepResult{ActiveTools: []string{}}, nil, nil},
		{"disabled", PrepareStepResult{DisableAllTools: true}, nil, nil},
		{"reserved", PrepareStepResult{ActiveTools: []string{"codemode", "handoff", "bash", "exec_command", "write_stdin"}}, nil, nil},
		{"removed", PrepareStepResult{ActiveTools: []string{"reply"}}, nil, nil},
		{"restricted", PrepareStepResult{ActiveTools: []string{"lookup"}, DisableHandoff: true}, []string{"codemode"}, []string{"lookup"}},
		{"replacement", PrepareStepResult{Tools: []AgentTool{scriptProbe("shell"), scriptProbe("grep")}}, []string{"codemode", "handoff", "shell"}, []string{"grep", "shell"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := []AgentTool{nil, scriptProbe("lookup"), scriptProbe("codemode"), scriptProbe("bash"), scriptProbe("exec_command"), scriptProbe("handoff"), scriptProbe("write_stdin")}
			m := &scriptModel{}
			_, err := NewAgent(m, WithTools(items...)).Stream(t.Context(), AgentStreamCall{
				Prompt: "test", PrepareStep: func(ctx context.Context, _ PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
					return ctx, tc.step, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			assertToolNames(t, m.calls[0].Tools, tc.want...)
			assertToolNames(t, m.calls[0].ScriptTools, tc.local...)
			if tc.step.Tools != nil {
				items = tc.step.Tools
			}
			var names []string
			for _, def := range ScriptDefinitions(filterAgentTools(items, tc.step.ActiveTools, tc.step.DisableAllTools), !tc.step.DisableHandoff) {
				names = append(names, def.Name)
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("estimated %v, want %v", names, tc.want)
			}
		})
	}
}

func TestScriptOnlyToolCannotBeForcedDirectly(t *testing.T) {
	m := &scriptModel{}
	engine := NewAgent(m, WithTools(scriptProbe("lookup")), WithToolChoice("lookup"))
	_, err := engine.Generate(t.Context(), AgentCall{Prompt: "find"})
	if err == nil || !strings.Contains(err.Error(), "codemode") || len(m.calls) != 0 {
		t.Fatalf("unexpected tool choice error %v, requests %d", err, len(m.calls))
	}
}

type scriptTextTool struct{ AgentTool }

func (t scriptTextTool) Info() ToolInfo {
	info := t.AgentTool.Info()
	info.OutputSchema = json.RawMessage(`{"type":"string"}`)
	return info
}

func TestCodeModeHonorsTextAndPagedObjectResults(t *testing.T) {
	text := scriptTextTool{model.NewAgentTool("lookup", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		return NewTextResponse(`{"count":42}`), nil
	})}
	bad := scriptTextTool{model.NewAgentTool("problem", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		result := NewTextErrorResponse("bad input")
		result.ScriptValue = "details"
		return result, nil
	})}
	value := scriptStructuredTool{model.NewAgentTool("page", "test", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
		return NewTextResponse(`{"large":"` + strings.Repeat("x", 1024) + `","count":42}`), nil
	})}
	language := &scriptModel{steps: []ToolCallContent{scriptCall("typed", `
		if (await tools.lookup({}) !== '{"count":42}') throw Error("parsed text")
		if ((await tools.page({})).count !== 42) throw Error("truncated object")
		const [bad] = await Promise.allSettled([tools.problem({})])
		if (bad.status !== "rejected") throw Error("resolved text error")
		return "typed results"
	`)}}
	store := &outputFixture{contents: make(map[string]string)}
	ctx := WithToolLimits(t.Context(), ToolLimits{OutputBytes: 256, Store: store})
	if _, err := NewAgent(language, WithTools(text, bad, value)).Stream(ctx, AgentStreamCall{Prompt: "inspect"}); err != nil {
		t.Fatal(err)
	}
	scriptResult(t, language.calls[1].Prompt, "typed results")
	if len(store.contents) == 0 {
		t.Fatal("large result never paged")
	}
}

func TestCodeModeScalarResults(t *testing.T) {
	for _, tc := range []struct{ schema, content string }{
		{`{"type":"boolean"}`, "false"},
		{`{"type":"integer"}`, "42"},
		{`{"type":["array","null"],"items":{"type":"string"}}`, "null"},
	} {
		value, err := scriptValue(NewTextResponse(tc.content), ToolResultContent{}, scriptOutput(json.RawMessage(tc.schema)))
		if err != nil || string(scriptJSON(value)) != tc.content {
			t.Errorf("schema %s returned %#v, %v", tc.schema, value, err)
		}
	}
}
