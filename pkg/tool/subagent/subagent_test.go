package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/codemode"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/internal/tooltest"
)

func subagentFixture(t *testing.T, factory Factory, event func(context.Context, Event) error) (*Scope, map[string]toolapi.Tool) {
	t.Helper()
	names := append(toolNames(Tools(nil, false)), "read", "write", "private_dynamic")
	scope := NewManager(factory, 3, 2).Scope(t.Context(), "main", ScopeOptions{AllowedTools: names, Event: event})
	t.Cleanup(func() { _ = scope.Close(context.Background()) })
	tools := map[string]toolapi.Tool{}
	for _, item := range Tools(scope, true) {
		tools[strings.TrimPrefix(item.Info().Name, subagentPrefix)] = item
	}
	return scope, tools
}

func runSubagent(t *testing.T, item toolapi.Tool, id, input string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := item.Run(ctx, model.ToolCall{Name: item.Info().Name, ID: id, Input: input})
	if err != nil || out.IsError {
		t.Fatalf("%s: %s %v", item.Info().Name, out.Content, err)
	}
	return out.Content
}

const subagentSchema = `{"type":"object","required":["ok"],"properties":{"ok":{"type":"boolean"}},"additionalProperties":false}`

func TestSubagentWaitOnceAndRestore(t *testing.T) {
	var attempts int
	var records []Event
	var mu sync.Mutex
	scope, tools := subagentFixture(t, func(_ context.Context, spec Spec, child *Scope) (Setup, error) {
		read := toolapi.Func(toolapi.Definition{Name: "read", Effects: []toolapi.Effect{toolapi.EffectRead}}, func(context.Context, struct{}) (toolapi.Result, error) { return toolapi.TextResult("read"), nil })
		items := append(Tools(child, false), read)
		return Setup{Tools: items, ModelName: spec.Model, Model: tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
			attempts++
			var names []string
			for _, tool := range call.Tools {
				names = append(names, tool.GetName())
			}
			if attempts <= 2 {
				estimated := child.PromptDefinitions(child.PromptTools(items))
				if len(names) != 0 || len(call.ScriptTools) != 0 || len(estimated) != 0 {
					t.Errorf("empty allowlist exposed %v", names)
				}
				if attempts == 1 {
					return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return `{"ok":"false"}`, nil }}.Stream(ctx, call)
				}
				return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return `{"ok":false}`, nil }}.Stream(ctx, call)
			}
			if spec.Model != "other" || !slices.Contains(names, "read") || !slices.Contains(names, "codemode") || slices.Contains(names, "handoff") || slices.Contains(names, "reply") {
				t.Errorf("updated task %v with %v", spec, names)
			}
			return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "again", nil }}.Stream(ctx, call)
		}}}, nil
	}, func(_ context.Context, e Event) error {
		mu.Lock()
		defer mu.Unlock()
		if e.ScriptID != "" {
			records = append(records, e)
		}
		return nil
	})
	body := runSubagent(t, tools["spawn"], "parent/1", `{"name":"test-agent","task":"Inspect.","once":true,"wait":true,"schema":`+subagentSchema+`,"tools":[]}`)
	if body != `{"result":{"ok":false}}` || attempts != 2 || scope.takeMail() != "" {
		t.Fatalf("waited reply: %s, %d", body, attempts)
	}
	if got := runSubagent(t, tools["list"], "list", "{}"); strings.Contains(got, "test-agent") {
		t.Fatalf("once task is visible: %s", got)
	}
	if got := runSubagent(t, tools["list"], "list", `{"archived":true}`); !strings.Contains(got, `"archived":true`) {
		t.Fatalf("missing archived agent: %s", got)
	}
	if got := runSubagent(t, tools["answer"], "answer", `{"name":"test-agent"}`); !strings.Contains(got, `"result":{"ok":false}`) {
		t.Fatal(got)
	}
	runSubagent(t, tools["configure"], "update", `{"name":"test-agent","model":"other","tools":["read"]}`)
	if got := runSubagent(t, tools["send"], "parent/2", `{"to":"test-agent","message":"Follow up.","wait":true}`); got != `{"text":"again"}` {
		t.Fatal(got)
	}
	tasks, err := scope.List(t.Context())
	if err != nil || len(tasks) != 1 || tasks[0].Archived || tasks[0].Report == nil || scope.takeMail() != "" {
		t.Fatalf("restored task %+v %v", tasks, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(records) != 4 || records[0].Outcome != nil || string(records[1].Outcome) != body || records[1].ID != records[3].ID {
		t.Fatalf("wrong receipts %+v", records)
	}
	recoverCall := SubagentRecovery(func(context.Context, string) (Event, error) { return records[1], nil })
	result, err := recoverCall(t.Context(), model.ToolCall{ID: "parent/1", Name: subagentPrefix + "spawn"})
	if err != nil || string(result.(json.RawMessage)) != body {
		t.Fatalf("recovery: %s, %v", result, err)
	}
	if _, err := recoverCall(t.Context(), model.ToolCall{ID: "parent/2", Name: subagentPrefix + "spawn"}); !errors.Is(err, codemode.ErrUncertain) {
		t.Fatalf("unrelated receipt accepted: %v", err)
	}
}

func TestSubagentRecoveryWithReusedProviderID(t *testing.T) {
	var receipts []Event
	var replies atomic.Int32
	scope, _ := subagentFixture(t, func(context.Context, Spec, *Scope) (Setup, error) {
		return Setup{Model: tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) {
			return fmt.Sprintf("answer %d", replies.Add(1)), nil
		}}}, nil
	}, func(_ context.Context, e Event) error {
		if e.Kind == "subagent.receipt" {
			receipts = append(receipts, e)
		}
		return nil
	})
	done := tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "done", nil }}
	step := 0
	parent := tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
		step++
		switch step {
		case 1:
			return tooltest.ToolCall("codemode", `return await tools.clara.subagent.spawn({name:"worker",task:"Inspect.",wait:true})`)
		case 2:
			return tooltest.ToolCall("codemode", `return await tools.clara.subagent.send({to:"worker",message:"Check again.",wait:true})`)
		}
		return done.Stream(ctx, call)
	}}
	// Save each dispatch before the host has committed a tool result.
	var pending []json.RawMessage
	mode := &core.CodeMode{Save: func(_ context.Context, data json.RawMessage) error {
		var run struct {
			Journal  codemode.Journal
			Receipts map[string]core.ScriptReceipt
		}
		if err := json.Unmarshal(data, &run); err != nil {
			return err
		}
		if len(run.Receipts) == 0 && len(run.Journal.Calls) == 1 && run.Journal.Calls[0].Status == "running" {
			pending = append(pending, data)
		}
		return nil
	}}
	engine := core.NewAgent(parent, core.WithTools(Tools(scope, true)...))
	if _, err := engine.Stream(t.Context(), core.AgentStreamCall{Prompt: "Delegate", CodeMode: mode}); err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 || len(receipts) != 4 || receipts[0].ScriptID == receipts[2].ScriptID {
		t.Fatalf("dispatches %d, receipts %+v", len(pending), receipts)
	}
	replay := func(snapshot json.RawMessage, history []Event) (string, error) {
		recoverCall := SubagentRecovery(func(_ context.Context, key string) (Event, error) {
			for _, event := range slices.Backward(history) {
				if event.ScriptID == key {
					return event, nil
				}
			}
			return Event{}, nil
		})
		var output string
		_, err := core.NewAgent(done).Stream(t.Context(), core.AgentStreamCall{
			Prompt: "Resume", CodeMode: &core.CodeMode{Pending: snapshot, Recover: recoverCall},
			OnToolResult: func(r core.ToolResultContent) error {
				if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](r.Result); ok {
					output = text.Text
				}
				return nil
			},
		})
		return output, err
	}
	if _, err := replay(pending[1], receipts[:2]); !errors.Is(err, codemode.ErrUncertain) {
		t.Fatalf("second call accepted the first call's receipt: %v", err)
	}
	for i, snapshot := range pending {
		if got, err := replay(snapshot, receipts); err != nil || !strings.Contains(got, fmt.Sprintf("answer %d", i+1)) {
			t.Fatalf("recovery of step %d: %q, %v", i+1, got, err)
		}
	}
}

func TestSubagentReplyFailure(t *testing.T) {
	var attempts int
	scope, tools := subagentFixture(t, func(_ context.Context, spec Spec, _ *Scope) (Setup, error) {
		return Setup{Model: tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) {
			attempts++
			if spec.Name == "fails" {
				return "", errors.New("model unavailable")
			}
			return "no structured result", nil
		}}}, nil
	}, nil)
	for _, args := range []string{`"schema":` + subagentSchema, `"schema":{"type":"string"},"wait":true`, `"schema":{"type":"object","properties":{"x":{"type":"invalid"}}},"wait":true`} {
		out, err := tools["spawn"].Run(t.Context(), model.ToolCall{Input: `{"name":"bad","task":"Inspect.",` + args + `}`})
		if err == nil && !out.IsError {
			t.Fatalf("accepted %s", args)
		}
	}
	if attempts != 0 {
		t.Fatal("invalid run started")
	}
	for _, name := range []string{"missing", "fails"} {
		result := runSubagent(t, tools["spawn"], name, `{"name":"`+name+`","task":"Return status.","once":true,"schema":`+subagentSchema+`}`)
		if !strings.Contains(result, `"error"`) {
			t.Fatalf("%s returned %s", name, result)
		}
	}
	if attempts != 3 || scope.takeMail() != "" {
		t.Fatalf("missing reply must be asked once, got %d total attempts", attempts)
	}
}

func TestSubagentParallelCodeMode(t *testing.T) {
	for _, slots := range []int{1, 2} {
		t.Run(fmt.Sprintf("slots=%d", slots), func(t *testing.T) { testSubagentParallelCodeMode(t, slots) })
	}
}

func testSubagentParallelCodeMode(t *testing.T, slots int) {
	var calls atomic.Int32
	both := make(chan struct{})
	scope, _ := subagentFixture(t, func(_ context.Context, spec Spec, child *Scope) (Setup, error) {
		return Setup{Tools: Tools(child, false), Model: tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
			if calls.Add(1) == int32(slots) {
				close(both)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-both:
			}
			return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return `{"ok":true}`, nil }}.Stream(ctx, call)
		}}}, nil
	}, nil)
	scope.manager.slots = make(chan struct{}, slots)
	idx := 0
	parent := tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
		for _, item := range call.Tools {
			if item.GetName() == "reply" || IsTool(item.GetName()) {
				t.Errorf("parent direct tool %s", item.GetName())
			}
		}
		idx++
		if idx == 1 {
			raw, _ := json.Marshal(map[string]string{"code": `return await Promise.all(["one","two"].map(name=>tools.clara__subagent__spawn({name, task:"Check", schema:` + subagentSchema + `, once:true})))`})
			return tooltest.ToolCall("codemode", string(raw))
		}
		return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "done", nil }}.Stream(ctx, call)
	}}
	var output string
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := core.NewAgent(parent, core.WithTools(Tools(scope, true)...)).Stream(ctx, core.AgentStreamCall{
		Prompt: "Delegate twice.", OnToolResult: func(result core.ToolResultContent) error {
			if result.ToolName == "codemode" {
				output = fmt.Sprintf("%+v", result.Result)
			}
			return nil
		},
	})
	if err != nil || calls.Load() != 2 || strings.Count(output, `"ok":true`) != 2 || scope.takeMail() != "" {
		t.Fatalf("parallel results: %s, calls %d, err %v", output, calls.Load(), err)
	}
}

func TestSubagentStopAndAsyncReports(t *testing.T) {
	started := make(chan struct{})
	scope, tools := subagentFixture(t, func(_ context.Context, spec Spec, _ *Scope) (Setup, error) {
		return Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, _ model.Call) (string, error) {
			if spec.Name == "slow" {
				close(started)
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "done", nil
		}}}, nil
	}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	results := make(chan toolapi.Result, 1)
	go func() {
		out, err := tools["spawn"].Run(ctx, model.ToolCall{ID: "wait", Input: `{"name":"slow","task":"Wait.","wait":true}`})
		if err != nil {
			t.Error(err)
		}
		results <- out
	}()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-started:
	}
	runSubagent(t, tools["stop"], "stop", `{"name":"slow","archive":true}`)
	if body := (<-results).Content; !strings.Contains(body, `"error"`) || scope.takeMail() != "" {
		t.Fatalf("stopped result %s", body)
	}
	runSubagent(t, tools["spawn"], "async", `{"name":"normal","task":"Finish."}`)
	decision, err := scope.Join(ctx, nil, "")
	if err != nil || !strings.Contains(decision.Feedback, "done") || scope.takeMail() != "" {
		t.Fatalf("mail not delivered exactly once: %s, %v", decision.Feedback, err)
	}
}

func TestSubagentContractsDuringLiveUpdate(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var step atomic.Int32
	scope, tools := subagentFixture(t, func(_ context.Context, spec Spec, child *Scope) (Setup, error) {
		read := toolapi.Func(toolapi.Definition{Name: "read", Effects: []toolapi.Effect{toolapi.EffectRead}}, func(context.Context, struct{}) (toolapi.Result, error) { return toolapi.TextResult("text"), nil })
		items := append(Tools(child, false), read)
		prepare := prompt.Prepare(prompt.Config{Subagent: true, Mode: prompt.Execute}, nil)
		return Setup{Provider: "test", ModelName: spec.Model, Tools: items, PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			next, result, err := prepare(ctx, step)
			if err != nil {
				return next, result, err
			}
			window, err := prompt.LoadWindow(result.ContextState)
			if err != nil {
				return next, result, err
			}
			previous := window.Projection.Tools
			window.Observe(result.Messages, child.PromptDefinitions(child.PromptTools(items)), "")
			if previous != window.Projection.Tools {
				t.Error("prompt measured stale child grants")
			}
			return next, result, nil
		}, Model: tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
			var names []string
			for _, item := range call.Tools {
				names = append(names, item.GetName())
			}
			switch step.Add(1) {
			case 1:
				if !slices.Equal(names, []string{"codemode", "read"}) || spec.Model != "one" {
					t.Errorf("initial tools %v and model %s", names, spec.Model)
				}
				close(started)
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-release:
				}
				return tooltest.ToolCall("read", "{}")
			case 2:
				if !slices.Equal(names, []string{"codemode", "handoff"}) || spec.Model != "two" || call.ProviderOptions.ReasoningEffort == nil || *call.ProviderOptions.ReasoningEffort != "high" {
					t.Errorf("after live update %v model %s effort %v", names, spec.Model, call.ProviderOptions.ReasoningEffort)
				}
			case 3:
				if len(names) != 0 {
					t.Errorf("unknown selector granted %v", names)
				}
			}
			return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "done", nil }}.Stream(ctx, call)
		}}}, nil
	}, nil)
	decode := func(action, input string, out any) {
		t.Helper()
		body := runSubagent(t, tools[action], action, input)
		if err := json.Unmarshal([]byte(body), out); err != nil {
			t.Fatal(body, err)
		}
	}
	var ack struct {
		Name, Conversation string
		Tools              []string
	}
	decode("spawn", `{"name":"scan","task":"Review","model":{"provider":"test","model":"one","thinking":"low"},"tools":["read","missing"]}`, &ack)
	if ack.Conversation == "" || ack.Name != "scan" || !slices.Contains(ack.Tools, subagentPrefix+"send") || slices.Contains(ack.Tools, "handoff") {
		t.Fatal(ack)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var update struct {
		Updated bool
		Note    string
		Tools   []string
	}
	decode("configure", `{"name":"scan","model":{"provider":"test","model":"two","thinking":"high"},"tools":["handoff"]}`, &update)
	if !update.Updated || update.Note == "" || !slices.Contains(update.Tools, "handoff") || slices.Contains(update.Tools, "read") {
		t.Fatal(update)
	}
	close(release)
	if _, err := scope.Wait(ctx, ack.Conversation, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Agents []subagentRow
		Tools  []subagentOffer
	}
	decode("list", "{}", &list)
	if len(list.Agents) != 1 || list.Agents[0].Conversation != ack.Conversation || list.Agents[0].Model == nil || list.Agents[0].Model.Model != "two" || list.Agents[0].State != "idle" || len(list.Tools) == 0 || list.Tools[0].About == "" {
		t.Fatalf("listed %+v", list)
	}
	decode("configure", `{"name":"scan","tools":["unknown"],"location":null,"model":null}`, &update)
	if len(update.Tools) != 0 {
		t.Fatal(update)
	}
	runSubagent(t, tools["send"], "send", `{"to":"scan","message":"Recheck","wait":true}`)
	if step.Load() != 3 {
		t.Fatal(step.Load())
	}
}

func TestSubagentHistoryReopensWithoutReplaying(t *testing.T) {
	var calls atomic.Int32
	build := func(_ context.Context, spec Spec, child *Scope) (Setup, error) {
		return Setup{ModelName: "test", Provider: "provider", Tools: Tools(child, false), Model: tooltest.TextModel{Reply: func(ctx context.Context, call model.Call) (string, error) {
			if calls.Add(1) == 1 {
				if len(call.Tools) != 0 || len(call.ScriptTools) != 0 || len(child.PromptDefinitions(child.PromptTools(Tools(child, false)))) != 0 {
					t.Error("empty allowlist should expose no tools")
				}
				return "original answer", nil
			}
			raw, _ := json.Marshal(call.Prompt)
			if !strings.Contains(string(raw), "original answer") || !strings.Contains(string(raw), "second task") {
				t.Errorf("missing child transcript: %s", raw)
			}
			return "second answer", nil
		}}}, nil
	}
	scope, tools := subagentFixture(t, build, nil)
	runSubagent(t, tools["spawn"], "spawn", `{"name":"reopen","task":"first task","once":true,"tools":[]}`)
	saved, err := scope.CheckpointSubagents()
	if err != nil || len(saved) != 1 {
		t.Fatalf("snapshot: %v", err)
	}
	if err := scope.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	reopened, tools := subagentFixture(t, build, nil)
	if err := reopened.RestoreSubagents(saved); err != nil {
		t.Fatal(err)
	}
	if got := runSubagent(t, tools["answer"], "answer", `{"name":"reopen"}`); !strings.Contains(got, "original answer") {
		t.Fatal(got)
	}
	runSubagent(t, tools["configure"], "update", `{"name":"reopen","tools":["codemode"]}`)
	if got := runSubagent(t, tools["send"], "send", `{"to":"reopen","message":"second task","wait":true}`); got != `{"text":"second answer"}` {
		t.Fatal(got)
	}
	list, err := reopened.List(t.Context())
	if err != nil || len(list) != 1 || saved[list[0].ID] == nil || list[0].Archived || calls.Load() != 2 {
		t.Fatalf("child %+v, %v, %d requests", list, err, calls.Load())
	}
}

func TestSubagentRefreshesGrantedMCPNamespace(t *testing.T) {
	var used atomic.Bool
	var steps atomic.Int32
	scope, tools := subagentFixture(t, func(_ context.Context, _ Spec, child *Scope) (Setup, error) {
		registered := Tools(child, false)
		prepare := func(ctx context.Context, _ core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			catalog := child.PromptTools(registered)
			expected := "mcp__repo__first"
			if used.Load() {
				expected = "mcp__repo__second"
			}
			if names := toolNames(catalog); !slices.Contains(names, expected) || slices.Contains(names, "mcp__other__secret") {
				t.Errorf("unexpected prompt catalog %v", names)
			}
			if defs := child.PromptDefinitions(catalog); len(defs) != 1 || defs[0].Name != "codemode" {
				t.Errorf("expected only codemode, got %v", defs)
			}
			return ctx, core.PrepareStepResult{Tools: catalog}, nil
		}
		return Setup{Tools: registered, PrepareStep: prepare, Model: tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
			var names []string
			for _, item := range call.ScriptTools {
				if strings.HasPrefix(item.GetName(), "mcp__") {
					names = append(names, item.GetName())
				}
			}
			if steps.Add(1) == 1 {
				if !slices.Equal(names, []string{"mcp__repo__first"}) {
					t.Errorf("initial MCP tools: %v", names)
				}
				return tooltest.ToolCall("codemode", `{"code":"return await tools.mcp__repo__first({})"}`)
			}
			if !slices.Equal(names, []string{"mcp__repo__second"}) {
				t.Errorf("refreshed MCP tools: %v", names)
			}
			return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "done", nil }}.Stream(ctx, call)
		}}}, nil
	}, nil)
	scope.options.MCPTools = func(model.LanguageModel) []toolapi.Tool {
		name := "mcp__repo__first"
		if used.Load() {
			name = "mcp__repo__second"
		}
		remote := func(name string) toolapi.Tool {
			return toolapi.Func(toolapi.Definition{Name: name, Effects: []toolapi.Effect{toolapi.EffectRead}}, func(context.Context, struct{}) (toolapi.Result, error) {
				used.Store(true)
				return toolapi.TextResult("ok"), nil
			})
		}
		return []toolapi.Tool{remote(name), remote("mcp__other__secret")}
	}
	got := runSubagent(t, tools["spawn"], "remote", `{"name":"remote","task":"Inspect","tools":["mcp__repo"],"wait":true}`)
	if !used.Load() || steps.Load() != 2 || !strings.Contains(got, "done") {
		t.Fatalf("MCP result: %s", got)
	}
}

func TestSubagentResumesBetweenScriptCalls(t *testing.T) {
	var replies atomic.Int32
	build := func(context.Context, Spec, *Scope) (Setup, error) {
		return Setup{Model: tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) {
			replies.Add(1)
			return "original answer", nil
		}}}, nil
	}
	const script = `await tools.clara.subagent.spawn({name:"check",task:"Inspect",once:true})
return (await tools.clara.subagent.answer({name:"check"})).text`
	done := tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "done", nil }}
	scope, _ := subagentFixture(t, build, nil)
	var snapshot json.RawMessage
	mode := &core.CodeMode{Subagents: scope, Save: func(_ context.Context, data json.RawMessage) error {
		var run struct{ Journal codemode.Journal }
		if err := json.Unmarshal(data, &run); err != nil {
			return err
		}
		if len(run.Journal.Calls) == 1 && run.Journal.Calls[0].Status == "ok" {
			snapshot = data
		}
		return nil
	}}
	parent := tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
		if snapshot == nil {
			return tooltest.ToolCall("codemode", script)
		}
		return done.Stream(ctx, call)
	}}
	engine := core.NewAgent(parent, core.WithTools(Tools(scope, true)...))
	if _, err := engine.Stream(t.Context(), core.AgentStreamCall{Prompt: "Delegate", CodeMode: mode}); err != nil || len(snapshot) == 0 {
		t.Fatalf("initial execution: %v, snapshot length %d", err, len(snapshot))
	}
	reopened, _ := subagentFixture(t, build, nil)
	engine = core.NewAgent(done, core.WithTools(Tools(reopened, true)...))
	var output string
	res, err := engine.Stream(t.Context(), core.AgentStreamCall{Prompt: "Resume", CodeMode: &core.CodeMode{Subagents: reopened, Pending: snapshot},
		OnToolResult: func(r core.ToolResultContent) error {
			if r.ToolName == "codemode" {
				output = fmt.Sprint(r.Result)
			}
			return nil
		}})
	if err != nil || replies.Load() != 1 || !strings.Contains(output, "original answer") || len(core.SubagentHistory(res.Messages)) != 1 {
		t.Fatalf("reopened: %v, replies %d, output %s", err, replies.Load(), output)
	}
}

type subagentEffortModel struct {
	tooltest.TextModel
	levels []string
}

func (m subagentEffortModel) ReasoningLevels() []string { return m.levels }

func TestSubagentEffortFollowsParentChoice(t *testing.T) {
	for _, mode := range []string{core.Swarm, core.Persistent} {
		t.Run(mode, func(t *testing.T) {
			factory := func(_ context.Context, spec Spec, _ *Scope) (Setup, error) {
				levels := map[string][]string{"one": {"low", "medium", "high"}, "two": {"quick", "deep"}}[spec.Model]
				m := subagentEffortModel{levels: levels}
				m.Reply = func(_ context.Context, call model.Call) (string, error) {
					if got := call.ProviderOptions.ReasoningEffort; got != nil {
						return string(*got), nil
					}
					return "default", nil
				}
				setup := Setup{Provider: "test", ModelName: spec.Model, Model: m, RuntimeMode: mode}
				if spec.Model == "one" {
					setup.Effort = "medium"
				}
				return setup, nil
			}
			scope, tools := subagentFixture(t, factory, nil)
			start := runSubagent(t, tools["spawn"], "start", `{"name":"work","task":"check","model":"one","reasoning":"low","wait":true}`)
			if start != `{"text":"low"}` {
				t.Fatal(start)
			}
			snapshots, err := scope.CheckpointSubagents()
			if err != nil || len(snapshots) != 1 {
				t.Fatalf("checkpoint: %d, %v", len(snapshots), err)
			}
			reopened, tools := subagentFixture(t, factory, nil)
			if err := reopened.RestoreSubagents(snapshots); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct{ name, update, want string }{
				{"resume", "", "low"},
				{"deep-review", `"reasoning":"high"`, "high"},
				{"reset", `"reasoning":null`, "medium"},
				{"custom", `"model":{"provider":"test","model":"two","thinking":"quick"}`, "quick"},
				{"plain", `"model":"plain"`, "default"},
			} {
				if tc.update != "" {
					runSubagent(t, tools["configure"], "update-"+tc.name, `{"name":"work",`+tc.update+`}`)
				}
				body := runSubagent(t, tools["send"], "send-"+tc.name, `{"to":"work","message":"check again","wait":true}`)
				if body != `{"text":"`+tc.want+`"}` {
					t.Fatalf("%s: got %s, want %q", tc.name, body, tc.want)
				}
				list := runSubagent(t, tools["list"], "list-"+tc.name, "{}")
				want := tc.want
				if want == "default" {
					want = "off"
				}
				if !strings.Contains(list, `"thinking":"`+want+`"`) {
					t.Fatalf("%s: %s", tc.name, list)
				}
			}
		})
	}
}

func TestSubagentSnapshotCompressionAndCompatibility(t *testing.T) {
	text := strings.Repeat("worker output\n", 10000) + "尾"
	state := savedSubagent{Info: Info{ID: "id", Name: "worker"}, Messages: []model.Message{model.NewUserMessage(text)}}
	legacy, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := state.encode()
	if err != nil || len(snapshot) >= len(legacy) {
		t.Fatalf("compression: %d vs %d bytes, %v", len(snapshot), len(legacy), err)
	}
	for _, data := range [][]byte{legacy, snapshot} {
		var restored savedSubagent
		if err := restored.decode(data); err != nil || len(restored.Messages) != 1 {
			t.Fatalf("failed to restore child transcript: %v", err)
		}
		part, ok := model.AsMessagePart[model.TextPart](restored.Messages[0].Content[0])
		if !ok || part.Text != text {
			t.Fatal("lost child transcript")
		}
	}
	var broken savedSubagent
	if err := broken.decode(snapshot[:len(snapshot)-1]); err == nil {
		t.Fatal("silently accepted a torn snapshot")
	}
}

func TestSubagentCloseSurvivesRestore(t *testing.T) {
	factory := func(context.Context, Spec, *Scope) (Setup, error) {
		return Setup{Location: &Location{Folder: "/resolved"}, Model: tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "ready", nil }}}, nil
	}
	original, tools := subagentFixture(t, factory, nil)
	runSubagent(t, tools["spawn"], "create", `{"name":"first","task":"Check","wait":true}`)
	before, err := original.CheckpointSubagents()
	if err != nil || len(before) != 1 {
		t.Fatalf("initial checkpoint: %d, %v", len(before), err)
	}
	lazy, lazyTools := subagentFixture(t, factory, nil)
	if err := lazy.RestoreSubagents(before); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		scope *Scope
		items map[string]toolapi.Tool
	}{{"active", original, tools}, {"restored", lazy, lazyTools}}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := runSubagent(t, tc.items["config"], "read", `{"name":"first"}`); !strings.Contains(got, `"folder":"/resolved"`) {
				t.Fatal(got)
			}
			runSubagent(t, tc.items["close"], "close", `{"target":"first"}`)
			delta, err := tc.scope.CheckpointSubagents()
			if err != nil || len(delta) != 1 {
				t.Fatalf("closing checkpoint: %d, %v", len(delta), err)
			}
			history := []model.Message{{Metadata: &model.MessageMetadata{Subagents: before}}, {Metadata: &model.MessageMetadata{Subagents: delta}}}
			fresh, _ := subagentFixture(t, factory, nil)
			if err := fresh.RestoreSubagents(core.SubagentHistory(history)); err != nil {
				t.Fatal(err)
			}
			if infos, err := fresh.List(t.Context()); err != nil || len(infos) != 0 {
				t.Fatalf("closed agent restored: %+v, %v", infos, err)
			}
		})
	}
}
