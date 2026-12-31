package model_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/composer"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/models/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
	modelstool "clara/pkg/tool/models"
	"clara/pkg/tool/subagent"
)

func readModelCatalog(t *testing.T, service *agent.Service, input string) modelstool.Page {
	t.Helper()
	result, err := service.ModelTools.List("one").Run(context.Background(), model.ToolCall{Name: "clara__model__list", Input: input})
	if err != nil || result.IsError {
		t.Fatalf("clara__model__list(%s): %+v, %v", input, result, err)
	}
	var page modelstool.Page
	if err := json.Unmarshal([]byte(result.Content), &page); err != nil {
		t.Fatalf("clara__model__list returned %q: %v", result.Content, err)
	}
	return page
}

func TestListModelsCatalogVisibilityAndPagination(t *testing.T) {
	ctx := context.Background()
	service := agenttest.New(t)
	agenttest.UseModelCatalog(t, service,
		relay.Model{ID: "c-custom", DisplayName: "Custom", InternalEnabled: true, Efforts: []string{"high"}, ReasoningLevels: []relay.ReasoningLevel{{Level: "high", DisplayName: "Thorough"}}},
		relay.Model{ID: "b-legacy", InternalEnabled: true, Efforts: []string{"low"}},
		relay.Model{ID: "x-api", APIEnabled: true, Efforts: []string{"medium"}},
		relay.Model{ID: "a-default", InternalEnabled: true},
	)

	first := readModelCatalog(t, service, `{"limit":2}`)
	if len(first.Models) != 2 || first.Models[0].Alias != "a-default" || first.Models[1].Alias != "b-legacy" || first.DefaultAlias != "a-default" {
		t.Fatalf("unexpected first page: %+v", first)
	}
	if first.Models[0].ReasoningLevels == nil || len(first.Models[0].ReasoningLevels) != 0 ||
		!slices.Equal(first.Models[1].ReasoningLevels, []modelstool.Level{{Level: "low"}}) {
		t.Fatalf("unexpected reasoning levels: %+v", first.Models)
	}
	if decoded, err := base64.RawURLEncoding.DecodeString(first.NextCursor); err != nil || string(decoded) != "b-legacy" {
		t.Fatalf("unexpected cursor %q: %v", first.NextCursor, err)
	}
	if err := service.DB.ManagedModel.DeleteOneID("b-legacy").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	last := readModelCatalog(t, service, fmt.Sprintf(`{"limit":1,"cursor":%q}`, first.NextCursor))
	if len(last.Models) != 1 || last.Models[0].Alias != "c-custom" || last.Models[0].DisplayName != "Custom" ||
		!slices.Equal(last.Models[0].ReasoningLevels, []modelstool.Level{{Level: "high", DisplayName: "Thorough"}}) ||
		last.DefaultAlias != "a-default" || last.NextCursor != "" {
		t.Fatalf("unexpected last page: %+v", last)
	}

	service.ListModels = (&relay.Service{ModelDemo: true}).Models
	demo := readModelCatalog(t, service, `{}`)
	if len(demo.Models) != 1 || demo.Models[0].Alias != "demo" || demo.DefaultAlias != "demo" || demo.NextCursor != "" ||
		!slices.Equal(demo.Models[0].ReasoningLevels, []modelstool.Level{{Level: "low"}, {Level: "medium"}, {Level: "high"}}) {
		t.Fatalf("unexpected demo catalog: %+v", demo)
	}
}

func TestTaskModelSelection(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	agenttest.UseModelCatalog(t, s,
		relay.Model{ID: "parent", InternalEnabled: true, Efforts: []string{"low", "medium", "high"}},
		relay.Model{ID: "child", InternalEnabled: true, Efforts: []string{"none", "max"}},
		relay.Model{ID: "plain", InternalEnabled: true},
		relay.Model{ID: "api-only", APIEnabled: true},
	)
	parent, err := s.LanguageModel(ctx, "one", "parent", "medium")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"", core.Swarm, core.Persistent} {
		j := turnstate.Job{Identity: turnstate.Identity{Account: "one"}, RuntimeMode: mode, Effort: "medium"}
		for _, tc := range []struct{ alias, effort, wantAlias, wantEffort string }{
			{"", "", "parent", "medium"},
			{"", "low", "parent", "low"},
			{"child", "", "child", ""},
			{"child", "none", "child", "none"},
			{"child", "max", "child", "max"},
			{"plain", "", "plain", ""},
			{"parent", "", "parent", ""},
		} {
			language, effort, err := s.ModelTools.SelectTaskModel(ctx, j, parent, subagent.Spec{Model: tc.alias, Reasoning: tc.effort})
			if err != nil {
				t.Fatal(err)
			}
			if language.Model() != tc.wantAlias || effort != tc.wantEffort {
				t.Errorf("mode %q, requested %q/%q, got %q/%q, want %q/%q", mode, tc.alias, tc.effort, language.Model(), effort, tc.wantAlias, tc.wantEffort)
			}
		}
	}
	for _, spec := range []subagent.Spec{{Model: "missing"}, {Model: "api-only"}, {Reasoning: "max"}, {Model: "child", Reasoning: "high"}, {Model: "plain", Reasoning: "none"}} {
		language, _, err := s.ModelTools.SelectTaskModel(ctx, turnstate.Job{Identity: turnstate.Identity{Account: "one"}}, parent, spec)
		if language != nil || !errors.Is(err, relay.ErrModel) || !strings.Contains(err.Error(), "clara__model__list") {
			t.Errorf("requested %q/%q, got %v, %v", spec.Model, spec.Reasoning, language, err)
		}
	}
}

func TestTaskOverrideRefreshesSameModelCapabilities(t *testing.T) {
	s := agenttest.New(t)
	parent := &agenttest.TaskModelFixture{Entry: relay.Model{ID: "main", Efforts: []string{"high"}}}
	agenttest.UseModelCatalog(t, s, relay.Model{ID: "main", InternalEnabled: true, Efforts: []string{"low", "high", "max"}})
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one"}, RuntimeMode: core.Swarm, Effort: "high"}
	for _, tc := range []struct {
		spec   subagent.Spec
		want   string
		levels []string
	}{
		{subagent.Spec{}, "high", []string{"high"}},
		{subagent.Spec{Model: "main"}, "", []string{"low", "high", "max"}},
		{subagent.Spec{Reasoning: "low"}, "low", []string{"low", "high", "max"}},
	} {
		language, effort, err := s.ModelTools.SelectTaskModel(t.Context(), j, parent, tc.spec)
		if err != nil {
			t.Fatal(err)
		}
		levels := language.(interface{ ReasoningLevels() []string }).ReasoningLevels()
		if effort != tc.want || !slices.Equal(levels, tc.levels) {
			t.Errorf("got %q with levels %v, want %q with levels %v", effort, levels, tc.want, tc.levels)
		}
	}
}

func TestParallelTaskModelsAndFollowup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	models := agenttest.CaptureTaskModels(t, s,
		relay.Model{ID: "parent", InternalEnabled: true, Efforts: []string{"high"}},
		relay.Model{ID: "fast", InternalEnabled: true, Efforts: []string{"low", "high"}},
		relay.Model{ID: "review", InternalEnabled: true, Efforts: []string{"max"}},
	)
	models["parent"].Reply = func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{
				"name": "lookup", "role": "researcher", "task": "Look up the data.", "model": "fast", "reasoning": "max",
			}), nil
		case 2:
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("lookup", "clara__subagent__spawn", `{"name":"lookup","role":"researcher","task":"Look up the data.","model":"fast","reasoning":"low"}`),
				agenttest.FixtureToolCall("review", "clara__subagent__spawn", `{"name":"audit","role":"reviewer","task":"Audit the report.","model":"review","reasoning":"max"}`),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		case 3:
			return agenttest.KnowledgeFixtureCall(t, "clara__subagent__wait", map[string]any{"target": "lookup"}), nil
		case 4:
			return agenttest.KnowledgeFixtureCall(t, "clara__subagent__send", map[string]any{"follow": true, "to": "lookup", "message": "Check the date."}), nil
		}
		return agenttest.ResidentTextStream("Done."), nil
	}
	started := map[string]chan struct{}{"fast": make(chan struct{}), "review": make(chan struct{})}
	for name, other := range map[string]string{"fast": "review", "review": "fast"} {
		models[name].Reply = func(ctx context.Context, _ model.Call, step int) (model.StreamResponse, error) {
			if step == 1 {
				close(started[name])
				select {
				case <-started[other]:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return agenttest.ResidentTextStream("Checked."), nil
		}
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
		Text: "Delegate two checks", Selection: &composer.ModelSelection{Alias: "parent", RuntimeMode: core.Swarm},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(models["fast"].Calls) != 2 || len(models["review"].Calls) != 1 {
		t.Fatalf("expected a lookup, follow-up and review, got %d fast and %d review requests", len(models["fast"].Calls), len(models["review"].Calls))
	}
	for alias, want := range map[string]string{"parent": "high", "fast": "low", "review": "max"} {
		for _, call := range models[alias].Calls {
			if level := call.ProviderOptions.ReasoningEffort; level == nil || string(*level) != want {
				t.Errorf("%s did not retain %s effort", alias, want)
			}
		}
	}
	result := agenttest.QuestionTestResults(models["parent"].Calls[1])["clara__subagent__spawn-fixture"]
	failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result)
	if !ok || !strings.Contains(failure.Error.Error(), "clara__model__list") {
		t.Fatalf("invalid override did not return a recoverable error: %+v", result)
	}
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(models["fast"].Calls[1], model.MessageRoleUser), "Check the date.")
}

func TestListModelsLimitAndInvalidCursor(t *testing.T) {
	models := make([]relay.Model, 31)
	for i := range models {
		models[i].ID = fmt.Sprintf("model-%02d", i)
	}
	service := agent.New(nil, nil, nil, nil, 0, nil)
	service.ListModels = func(context.Context, string) ([]relay.Model, string, error) { return models, "", nil }
	for _, test := range []struct {
		input string
		count int
	}{
		{input: `{}`, count: 10},
		{input: `{"limit":-1}`, count: 10},
		{input: `{"limit":1000}`, count: 30},
	} {
		page := readModelCatalog(t, service, test.input)
		if len(page.Models) != test.count || page.NextCursor == "" {
			t.Fatalf("clara__model__list(%s) returned %d entries and cursor %q", test.input, len(page.Models), page.NextCursor)
		}
	}
	_, err := service.ModelTools.List("one").Run(context.Background(), model.ToolCall{Name: "clara__model__list", Input: `{"cursor":"invalid!"}`})
	if !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("malformed cursor returned %v", err)
	}
	models = nil
	page := readModelCatalog(t, service, `{}`)
	if page.Models == nil || len(page.Models) != 0 || page.DefaultAlias != "" || page.NextCursor != "" {
		t.Fatalf("unexpected empty page: %+v", page)
	}
}

func TestListModelsForMainAgentsOnly(t *testing.T) {
	for _, kind := range []string{"ordinary", "plan", "resident"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			routing := &relay.Service{ModelDemo: true}
			s.ListModels, s.SelectModel = routing.Models, routing.SelectModel
			chat := agenttest.OrdinaryTest(t, s)
			run := s.Execution.Run
			switch kind {
			case "resident":
				var err error
				chat, err = s.Conversations.Ensure(ctx, "one")
				if err != nil {
					t.Fatal(err)
				}
				run = func(ctx context.Context, j turnstate.Job) error {
					return s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply)
				}
			case "plan":
				if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			capture := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					return agenttest.KnowledgeFixtureCall(t, "clara__model__list", map[string]any{}), nil
				case 2:
					return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{
						"name": "catalog_research", "role": "researcher", "wait": true, "task": "Check the task.", "model": "demo", "reasoning": "low",
					}), nil
				case 3:
					return agenttest.ResidentTextStream("Checked."), nil
				}
				return agenttest.ResidentTextStream(""), nil
			}}
			s.Model = capture
			agenttest.SubmitTest(t, s, chat.ID, "Inspect with a researcher", "steer")
			if err := run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(capture.Calls) != 4 {
				t.Fatalf("expected catalog, delegation, researcher and resumed requests, got %d", len(capture.Calls))
			}
			for i, call := range capture.Calls {
				if agenttest.PromptTool(call, "clara__model__list") != (i != 2) {
					t.Fatalf("unexpected catalog visibility on request %d", i)
				}
			}
			agenttest.RequirePromptText(t, agenttest.RequireDeveloperPrefix(t, capture.Calls[0]), "await tools.clara__model__list({})", "Set reasoning per task", "Omit model and reasoning to inherit")
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[1], "clara__model__list"), `"alias":"demo"`, `"level":"low"`)
			if effort := capture.Calls[2].ProviderOptions.ReasoningEffort; effort == nil || *effort != "low" {
				t.Fatalf("child did not receive requested reasoning level: %v", effort)
			}
		})
	}
}
