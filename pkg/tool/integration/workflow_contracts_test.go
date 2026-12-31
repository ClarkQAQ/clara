package integration

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"clara/pkg/model"
	toolapi "clara/pkg/tool"
	goaltool "clara/pkg/tool/goal"
	mcptool "clara/pkg/tool/mcp"
	plantool "clara/pkg/tool/plan"
	"clara/pkg/tool/question"
	"clara/pkg/tool/run"
	"clara/pkg/tool/subagent"
	terminaltool "clara/pkg/tool/terminal"
	"clara/pkg/tool/verification"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/jsonschema-go/jsonschema"
)

type schemaCatalog struct{ mcptool.Caller }

func (schemaCatalog) CanonicalTools() []mcptool.Tool {
	return []mcptool.Tool{{Server: "fixture", Name: "demo", InputSchema: json.RawMessage(`{"type":"object"}`), OutputSchema: json.RawMessage(`{"type":"integer"}`)}}
}

func TestWorkflowOutputSchemas(t *testing.T) {
	goal := goaltool.New(goaltool.State{}, nil)
	plan := &plantool.Memory{}
	probe := new(subagent.Scope)
	task := subagent.Info{ID: "t", Name: "review", Role: "explorer", Status: "completed",
		Structured: json.RawMessage(`{"passed":true}`), Report: &subagent.Report{ID: "r"},
		Sources: []subagent.DecisionQuote{{DecisionSource: subagent.DecisionSource{Message: "#1", Kind: "decision"}}}}
	questions := question.Tools()
	receipt := map[string]string{"status": "posted", "question_id": "q"}
	reply := question.Replies{{QuestionItemID: "q", Question: "Language?", Answer: "Go"}}
	check := func(item toolapi.Tool, value any, rejected any) {
		t.Helper()
		var schema jsonschema.Schema
		if err := json.Unmarshal(item.Info().OutputSchema, &schema); err != nil {
			t.Fatalf("%s schema: %v", item.Info().Name, err)
		}
		validator, err := schema.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		validate := func(data any) error {
			raw, err := json.Marshal(data)
			if err != nil {
				t.Fatal(err)
			}
			var result any
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			return validator.Validate(result)
		}
		if err := validate(value); err != nil {
			t.Errorf("%s rejected %T: %v", item.Info().Name, value, err)
		}
		if validate(rejected) == nil {
			t.Errorf("%s accepted unexpected output %v", item.Info().Name, rejected)
		}
	}
	check(goal.Get(), goal.State(), "goal")
	check(plantool.Get(plan), plantool.State{}, "plan")
	check(questions[0], reply, receipt)
	check(questions[1], receipt, reply)
	for _, item := range subagent.ToolsWithACP(nil, subagent.NewACPBackend(nil, 1), probe) {
		if item.Info().Name == "clara__subagent__list" {
			check(item, acpsdk.ListSessionsResponse{Sessions: []acpsdk.SessionInfo{{SessionId: "s", Cwd: "/"}}}, task)
		}
	}
	for _, item := range []toolapi.Tool{subagent.WaitAgent(probe)} {
		check(item, task, []subagent.Info{task})
		check(item, "Wait ended.", []subagent.Info{task})
	}
	for _, item := range subagent.Tools(nil, true) {
		switch item.Info().Name {
		case "clara__subagent__spawn", "clara__subagent__send":
			for _, value := range []string{`{"text":"done"}`, `{"result":{"passed":true}}`, `{"error":"failed"}`} {
				check(item, json.RawMessage(value), map[string]any{})
			}
		case "clara__subagent__list":
			check(item, json.RawMessage(`{"agents":[]}`), task)
		case "clara__subagent__answer":
			check(item, json.RawMessage(`{"state":"idle","text":"done","result":{"x":1}}`), task)
		case "clara__subagent__stop":
			check(item, json.RawMessage(`{"stopped":true}`), task)
		case "clara__subagent__configure":
			check(item, json.RawMessage(`{"updated":true,"note":"next request"}`), task)
		}
	}
	remote := (&mcptool.Tools{Caller: schemaCatalog{}}).All()[0]
	check(remote, json.RawMessage(`{"content":[{"type":"resource","resource":{"uri":"file:///a","text":"ok"}}],"structuredContent":2}`),
		json.RawMessage(`{"content":[],"structuredContent":"2"}`))
	items := []toolapi.Tool{goal.Update(), plantool.UpdateTool(plan), plantool.UpdateTracked(nil), verification.Report(), new(run.Runtime).Sleep(),
		subagent.CloseAgent(probe)}
	for _, item := range append(items, mcptool.Helpers("demo", nil, func(name string) string { return name })...) {
		check(item, "text", task)
	}
}

func TestWorkflowInputDependencies(t *testing.T) {
	ordinary := plantool.UpdateTool(&plantool.Memory{}).Info()
	tracked := plantool.UpdateTracked(nil).Info()
	if !slices.Contains(ordinary.Required, "plan") || ordinary.Parameters["status"] != nil || ordinary.Parameters["outcome"] != nil ||
		slices.Contains(tracked.Required, "plan") || tracked.Parameters["status"] != nil || tracked.Parameters["outcome"] == nil {
		t.Fatal("ordinary and approved checklist schemas must match their available operations")
	}
	terminal := terminaltool.NewManager(func(context.Context, terminaltool.Request) (terminaltool.Frame, error) {
		t.Fatal("invalid request reached the terminal")
		return terminaltool.Frame{}, nil
	}, nil)
	defer terminal.Close()
	items := append(question.Tools(), subagent.WaitAgent(new(subagent.Scope)), verification.Report())
	items = append(items, terminal.Tools()...)
	scope := subagent.NewManager(nil, 1, 1).Scope(t.Context(), "main", subagent.ScopeOptions{})
	defer scope.Close(t.Context())
	items = append(items, subagent.Tools(scope, true)...)
	items = append(items, mcptool.Helpers("demo", nil, func(name string) string { return name })...)
	items = append(items, new(goaltool.Goal).Update())
	for _, test := range []struct{ tool, input, field string }{
		{question.Ask, `{"questions":[{"id":"q","text":"One?"},{"id":"q","text":"Two?"}]}`, "questions[1].id"},
		{question.AskAsync, `{"questions":[{"id":"q","text":"One?","options":["a"],"recommended":"b"}]}`, "questions[0].recommended"},
		{"clara__subagent__wait", `{"review":{"report_id":"r","checks":[{"criterion":"test","outcome":"passed","evidence":"ok"}],"verdict":"passed"}}`, "target"},
		{verification.Name, `{"status":"waiting","evidence":"in progress"}`, "delay_ms"},
		{verification.Name, `{"status":"passed","evidence":" "}`, "evidence"},
		{"clara__terminal__read", `{"window":1,"match":"["}`, "match"},
		{"clara__terminal__send", `{"window":1,"keys":["Enter"]}`, "window"},
		{"clara__subagent__spawn", `{"name":"one","task":"Inspect","schema":{"type":"object"}}`, "wait=true or once=true"},
		{"clara__subagent__spawn", `{"name":"one","task":" "}`, "task"},
		{"clara__subagent__send", `{"to":"main","message":"answer","wait":true}`, "main"},
		{"get_prompt", `{"name":"demo","arguments":{"input":42}}`, "arguments"},
		{"update_goal", `{"status":"blocked","summary":" "}`, "summary"},
	} {
		i := slices.IndexFunc(items, func(item toolapi.Tool) bool { return item.Info().Name == test.tool })
		if i < 0 {
			t.Fatalf("missing tool %s", test.tool)
		}
		out, err := items[i].Run(t.Context(), model.ToolCall{Input: test.input})
		message := out.Content
		if err != nil {
			message = err.Error()
		}
		if err == nil && !out.IsError || !strings.Contains(message, test.field) {
			t.Errorf("%s: expected error mentioning %s, got %q", test.tool, test.field, message)
		}
	}
}
