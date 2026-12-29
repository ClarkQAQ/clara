package subagent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/plan"
	"clara/pkg/tool/shell"
	"clara/pkg/util/errs"
)

type interruptedTaskModel struct {
	model.LanguageModel
	requests int
}

func (m *interruptedTaskModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	m.requests++
	parts := []model.StreamPart{{Type: model.StreamPartTypeTextStart, ID: "reply"}}
	if m.requests == 1 {
		parts = append(parts, model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "reply", Delta: "Partial reply"})
	} else {
		parts = append(parts,
			model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "reply", Delta: "Complete reply"},
			model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "reply"},
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop})
	}
	return slices.Values(parts), nil
}

func TestLocalTaskRetriesInterruptedStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		language := &interruptedTaskModel{}
		manager := NewManager(func(context.Context, Spec, *Scope) (Setup, error) {
			return Setup{Model: language, MaxRetries: new(1)}, nil
		}, 1, 1)
		scope := manager.Scope(t.Context(), "parent", ScopeOptions{})
		defer scope.Close(t.Context())
		info, err := scope.Spawn(t.Context(), Spec{Name: "research", Role: "researcher", Message: "Summarize the results."})
		if err != nil {
			t.Fatal(err)
		}
		info, err = scope.Wait(t.Context(), info.ID, time.Minute)
		if err != nil || language.requests != 2 || info.Status != "completed" || info.Result != "Complete reply" {
			t.Fatalf("child made %d requests, result %+v, wait error %v", language.requests, info, err)
		}
	})
}

func TestSubagentRejectsInvalidRequestsBeforeStarting(t *testing.T) {
	_, tools := subagentFixture(t, func(context.Context, Spec, *Scope) (Setup, error) {
		t.Fatal("invalid subagent started")
		return Setup{}, nil
	}, nil)
	for _, input := range []string{`{"name":"bad/name","task":"Inspect."}`, `{"name":"main","task":"Inspect."}`, `{"name":"nested","task":"Inspect.","plan_mode":false}`, `{"name":"empty","task":" "}`, `{"task_name":"nested","message":"Inspect."}`} {
		out, err := tools["spawn"].Run(plan.WithMode(t.Context(), true), model.ToolCall{Input: input})
		if err == nil && !out.IsError {
			t.Fatalf("invalid spawn accepted: %s", input)
		}
	}
}

func spawnTool(scope *Scope) tool.Tool {
	for _, item := range Tools(scope, true) {
		if item.Info().Name == subagentPrefix+"spawn" {
			return item
		}
	}
	panic("missing spawn")
}

func TestDirectTaskScopeErrorsIdentifyInvalidFields(t *testing.T) {
	scope := NewManager(nil, 1, 1).Scope(t.Context(), "parent", ScopeOptions{})
	for _, test := range []struct {
		spec  Spec
		field string
	}{
		{Spec{Name: "repo-survey", Role: "explorer", Message: "Inspect."}, "task_name"},
		{Spec{Name: "repo_survey", Role: " ", Message: "Inspect."}, "role"},
		{Spec{Name: "repo_survey", Role: "explorer", Message: " \t"}, "message"},
	} {
		_, err := scope.Spawn(t.Context(), test.spec)
		if !errs.IsCode(err, errs.CodeInvalidArgument) || !strings.Contains(err.Error(), test.field) || !strings.Contains(err.Error(), "No task was started") {
			t.Fatal("direct API returned unclear validation error", err)
		}
	}
}

func TestCommandCatalogExposesShell(t *testing.T) {
	commands := shell.NewCommands(shell.NewLocal())
	tools := commands.All()
	if len(tools) != 1 || tools[0].Info().Name != "shell" {
		t.Fatalf("command catalog %v", toolNames(tools))
	}
	if err := plan.Exploration(t.Context(), tools[0].Info(), model.ToolCall{}); err != nil {
		t.Fatalf("shell unavailable in Plan Mode: %v", err)
	}
	legacy := tools[0].Info()
	legacy.Name = "bash"
	if err := plan.Exploration(t.Context(), legacy, model.ToolCall{}); err == nil || subagentNamespace(legacy.Name) != "" {
		t.Fatal("legacy command was granted")
	}
}
