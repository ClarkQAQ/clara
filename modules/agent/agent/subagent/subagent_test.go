package subagent_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/codemode"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
)

func TestSubagentRecoverWaitingCalls(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "recovery", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "delegate", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if state, err := s.Execution.Begin(ctx, j); err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	var pending json.RawMessage
	crash := errors.New("worker interrupted")
	_, err = codemode.Run(ctx, codemode.Options{
		ID: "code_1", Parallel: 2,
		Code:  `return await Promise.all(["child1","child2"].map(name => tools.clara__subagent__spawn({name, task:"Check.", wait:true})))`,
		Tools: []codemode.Tool{{Name: "clara__subagent__spawn"}},
		Save: func(_ context.Context, journal *codemode.Journal) error {
			if len(journal.Calls) == 2 && journal.Calls[1].Status == "running" {
				pending = json.RawMessage(host.PromptJSON(map[string]any{"journal": journal}))
				return crash
			}
			return nil
		},
	})
	if !errors.Is(err, crash) || pending == nil {
		t.Fatalf("missing in-flight journal: %v", err)
	}
	for _, item := range []subagent.Event{
		{At: 1, ID: "child1", ScriptID: "code_1/c1", Kind: "subagent.receipt"},
		{At: 2, ID: "child2", ScriptID: "code_1/c2", Kind: "subagent.receipt"},
		{At: 3, ID: "child1", ScriptID: "code_1/c1", Kind: "subagent.receipt", Outcome: json.RawMessage(`{"result":{"ok":true}}`)},
	} {
		if err := s.Events.EmitRunning(ctx, j, "team", host.PromptJSON(item)); err != nil {
			t.Fatal(err)
		}
	}
	if state, err := s.Execution.Begin(ctx, j); err != nil || state == nil {
		t.Fatalf("resume: %v", err)
	}
	recoverCall := s.Subagents.RecoverSubagent(j)
	call := model.ToolCall{Name: "clara__subagent__spawn", ID: "code_1/c1"}
	answer, err := recoverCall(ctx, call)
	if err != nil || host.PromptJSON(answer) != `{"result":{"ok":true}}` {
		t.Fatalf("completed child: %v %v", answer, err)
	}
	call.ID = "code_1/c2"
	answer, err = recoverCall(ctx, call)
	if err != nil || answer.(map[string]string)["error"] == "" {
		t.Fatalf("interrupted child: %v %v", answer, err)
	}
	call.ID = "code_1/c3"
	if _, err := recoverCall(ctx, call); !errors.Is(err, codemode.ErrUncertain) {
		t.Fatalf("unmatched call: %v", err)
	}
	var output string
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step != 1 {
			t.Errorf("unexpected model step %d", step)
		}
		return agenttest.ResidentTextStream("Integrated."), nil
	}}
	_, err = core.NewAgent(language).Stream(ctx, core.AgentStreamCall{
		Prompt: "Resume", CodeMode: &core.CodeMode{Pending: pending, Recover: recoverCall},
		OnToolCall: func(c core.ToolCallContent) error {
			if c.ToolName != "codemode" {
				t.Errorf("repeated child dispatch %s", c.ToolName)
			}
			return nil
		},
		OnToolResult: func(r core.ToolResultContent) error {
			if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](r.Result); ok {
				output = text.Text
			}
			return nil
		},
	})
	if err != nil || !strings.Contains(output, `"result":{"ok":true}`) || !strings.Contains(output, `"error":`) {
		t.Fatalf("script replay lost a child: %s, %v", output, err)
	}
}
