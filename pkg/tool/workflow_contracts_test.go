package tool

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"clara/pkg/model"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestWorkflowOutputSchemas(t *testing.T) {
	goal := NewGoal(GoalState{}, nil)
	plan := &MemoryPlan{}
	probe := &taskProbe{}
	task := TaskInfo{ID: "t", Name: "review", Role: "explorer", Status: "completed",
		Structured: json.RawMessage(`{"passed":true}`), Report: &TaskReport{ID: "r"},
		Sources: []DecisionQuote{{DecisionSource: DecisionSource{Message: "#1", Kind: "decision"}}}}
	questions := QuestionTools()
	receipt := questionReceipt{Status: "posted", ID: "q"}
	reply := QuestionReplies{{QuestionItemID: "q", Question: "Language?", Answer: "Go"}}
	check := func(item Tool, value any, rejected any) {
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
	check(GetPlan(plan), PlanState{}, "plan")
	check(questions[0], reply, receipt)
	check(questions[1], receipt, reply)
	check(SpawnAgent(probe), task, "timeout")
	check(ListAgents(probe), []TaskInfo{task}, task)
	check(ListACPSessions(nil), acpsdk.ListSessionsResponse{Sessions: []acpsdk.SessionInfo{{SessionId: "s", Cwd: "/"}}}, task)
	for _, item := range []Tool{RunTask(probe), WaitAgent(probe)} {
		check(item, task, []TaskInfo{task})
		check(item, "Wait ended.", []TaskInfo{task})
	}
	for _, item := range SubagentTools(nil, true) {
		switch item.Info().Name {
		case subagentPrefix + "spawn", subagentPrefix + "send":
			for _, value := range []string{`{"text":"done"}`, `{"result":{"passed":true}}`, `{"error":"failed"}`} {
				check(item, json.RawMessage(value), map[string]any{})
			}
		case subagentPrefix + "list":
			check(item, json.RawMessage(`{"agents":[]}`), task)
		case subagentPrefix + "answer":
			check(item, json.RawMessage(`{"state":"idle","text":"done","result":{"x":1}}`), task)
		case subagentPrefix + "stop":
			check(item, json.RawMessage(`{"stopped":true}`), task)
		case subagentPrefix + "update":
			check(item, json.RawMessage(`{"updated":true,"note":"next request"}`), task)
		}
	}
	mcp := new(MCPTools)
	remote := mcp.remoteTool(MCPTool{OutputSchema: json.RawMessage(`{"type":"integer"}`)}, "demo")
	check(remote, json.RawMessage(`{"content":[{"type":"resource","resource":{"uri":"file:///a","text":"ok"}}],"structuredContent":2}`),
		json.RawMessage(`{"content":[],"structuredContent":"2"}`))
	submit, err := newSubagentReply(map[string]any{"type": "object"})
	if err != nil {
		t.Fatal(err)
	}
	items := []Tool{goal.Update(), UpdatePlan(plan), UpdateTrackedPlan(nil), reportVerification(), new(Runtime).Sleep(),
		SendMessage(probe), FollowupTask(probe), CloseAgent(probe), InterruptAgent(probe), submit.tool}
	for _, item := range append(items, mcp.resourceTools("demo", func(name string) string { return name })...) {
		check(item, "text", task)
	}
}

func TestWorkflowInputDependencies(t *testing.T) {
	ordinary := UpdatePlan(&MemoryPlan{}).Info()
	tracked := UpdateTrackedPlan(nil).Info()
	if !slices.Contains(ordinary.Required, "plan") || ordinary.Parameters["status"] != nil ||
		slices.Contains(tracked.Required, "plan") || tracked.Parameters["status"] == nil {
		t.Fatal("ordinary and approved checklist schemas must match their available operations")
	}
	terminal := NewTerminalManager(func(context.Context, TerminalRequest) (TerminalFrame, error) {
		t.Fatal("invalid request reached the terminal")
		return TerminalFrame{}, nil
	}, nil)
	defer terminal.Close()
	items := append(QuestionTools(), WaitAgent(&taskProbe{}), reportVerification())
	items = append(items, terminal.Tools()...)
	scope := NewTaskManager(nil, 1, 1).Scope(t.Context(), "main", ScopeOptions{})
	defer scope.Close(t.Context())
	items = append(items, SubagentTools(scope, true)...)
	items = append(items, new(MCPTools).resourceTools("demo", func(name string) string { return name })...)
	items = append(items, SpawnAgent(NewACPTaskBackend(nil, 1)), new(Goal).Update())
	for _, test := range []struct{ tool, input, field string }{
		{QuestionTool, `{"questions":[{"id":"q","text":"One?"},{"id":"q","text":"Two?"}]}`, "questions[1].id"},
		{AsyncQuestionTool, `{"questions":[{"id":"q","text":"One?","options":["a"],"recommended":"b"}]}`, "questions[0].recommended"},
		{"wait_agent", `{"review":{"report_id":"r","checks":[{"criterion":"test","outcome":"passed","evidence":"ok"}],"verdict":"passed"}}`, "target"},
		{verificationToolName, `{"status":"waiting","evidence":"in progress"}`, "delay_ms"},
		{verificationToolName, `{"status":"passed","evidence":" "}`, "evidence"},
		{terminalPrefix + "read", `{"window":1,"match":"["}`, "match"},
		{terminalPrefix + "send", `{"window":1,"keys":["Enter"]}`, "window"},
		{subagentPrefix + "spawn", `{"name":"one","task":"Inspect","schema":{"type":"object"}}`, "wait=true or once=true"},
		{subagentPrefix + "spawn", `{"name":"one","task":" "}`, "task"},
		{subagentPrefix + "send", `{"to":"main","message":"answer","wait":true}`, "main"},
		{"spawn_agent", `{"task_name":"one","role":"external","message":"Check","model":"custom"}`, "model"},
		{"get_prompt", `{"name":"demo","arguments":{"input":42}}`, "arguments"},
		{"update_goal", `{"status":"blocked","summary":" "}`, "summary"},
	} {
		i := slices.IndexFunc(items, func(item Tool) bool { return item.Info().Name == test.tool })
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
