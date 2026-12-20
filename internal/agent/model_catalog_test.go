package agent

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

	"clara/internal/relay"
	"clara/internal/runtimesettings"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func readModelCatalog(t *testing.T, service *Service, input string) modelCatalogPage {
	t.Helper()
	result, err := service.listModelsTool("one").Run(context.Background(), model.ToolCall{Name: "list_models", Input: input})
	if err != nil || result.IsError {
		t.Fatalf("list_models(%s): %+v, %v", input, result, err)
	}
	var page modelCatalogPage
	if err := json.Unmarshal([]byte(result.Content), &page); err != nil {
		t.Fatalf("list_models returned %q: %v", result.Content, err)
	}
	return page
}

func useModelCatalog(t *testing.T, s *Service, models ...relay.Model) {
	t.Helper()
	routing := &relay.Service{DB: s.DB}
	s.ListModels, s.SelectModel, s.ResolveModel = routing.Models, routing.SelectModel, routing.AgentModel
	for _, entry := range models {
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DB.ManagedModel.Create().SetID(entry.ID).SetConfig(string(raw)).Exec(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

type taskModelFixture struct {
	inputImageCapture
	entry relay.Model
}

func (m *taskModelFixture) Model() string                            { return m.entry.ID }
func (m *taskModelFixture) ReasoningLevels() []string                { return m.entry.Efforts }
func (m *taskModelFixture) ImageLimits() runtimesettings.ModelLimits { return m.entry.Limits }

func captureTaskModels(t *testing.T, s *Service, entries ...relay.Model) map[string]*taskModelFixture {
	t.Helper()
	useModelCatalog(t, s, entries...)
	models := make(map[string]*taskModelFixture)
	for _, entry := range entries {
		fixture := &taskModelFixture{entry: entry}
		fixture.modalities = entry.Modalities
		models[entry.ID] = fixture
	}
	s.ResolveModel = func(_ context.Context, _, alias, _ string) (model.LanguageModel, error) {
		if models[alias] == nil {
			return nil, relay.ErrModel
		}
		return models[alias], nil
	}
	return models
}

func TestListModelsCatalogVisibilityAndPagination(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	useModelCatalog(t, service,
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
		!slices.Equal(first.Models[1].ReasoningLevels, []modelCatalogLevel{{Level: "low"}}) {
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
		!slices.Equal(last.Models[0].ReasoningLevels, []modelCatalogLevel{{Level: "high", DisplayName: "Thorough"}}) ||
		last.DefaultAlias != "a-default" || last.NextCursor != "" {
		t.Fatalf("unexpected last page: %+v", last)
	}

	service.ListModels = (&relay.Service{ModelDemo: true}).Models
	demo := readModelCatalog(t, service, `{}`)
	if len(demo.Models) != 1 || demo.Models[0].Alias != "demo" || demo.DefaultAlias != "demo" || demo.NextCursor != "" ||
		!slices.Equal(demo.Models[0].ReasoningLevels, []modelCatalogLevel{{Level: "low"}, {Level: "medium"}, {Level: "high"}}) {
		t.Fatalf("unexpected demo catalog: %+v", demo)
	}
}

func TestTaskModelSelection(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	useModelCatalog(t, s,
		relay.Model{ID: "parent", InternalEnabled: true, Efforts: []string{"low", "medium", "high"}},
		relay.Model{ID: "child", InternalEnabled: true, Efforts: []string{"none", "max"}},
		relay.Model{ID: "plain", InternalEnabled: true},
		relay.Model{ID: "api-only", APIEnabled: true},
	)
	parent, err := s.languageModel(ctx, "one", "parent", "medium")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"", core.Ultra, core.Persistent} {
		j := job{account: "one", runtimeMode: mode, effort: "medium"}
		for _, tc := range []struct{ alias, effort, wantAlias, standard, enhanced string }{
			{"", "", "parent", "medium", "high"},
			{"", "low", "parent", "low", "low"},
			{"child", "", "child", "", "max"},
			{"child", "none", "child", "none", "none"},
			{"plain", "", "plain", "", ""},
			{"parent", "", "parent", "", "high"},
		} {
			want := tc.standard
			if mode != "" {
				want = tc.enhanced
			}
			language, effort, err := s.selectTaskModel(ctx, j, parent, tool.TaskSpec{Model: tc.alias, Reasoning: tc.effort})
			if err != nil {
				t.Fatal(err)
			}
			if language.Model() != tc.wantAlias || effort != want {
				t.Errorf("mode %q, requested %q/%q, got %q/%q, want %q/%q", mode, tc.alias, tc.effort, language.Model(), effort, tc.wantAlias, want)
			}
		}
	}
	for _, spec := range []tool.TaskSpec{{Model: "missing"}, {Model: "api-only"}, {Reasoning: "max"}, {Model: "child", Reasoning: "high"}, {Model: "plain", Reasoning: "none"}} {
		language, _, err := s.selectTaskModel(ctx, job{account: "one"}, parent, spec)
		if language != nil || !errors.Is(err, relay.ErrModel) || !strings.Contains(err.Error(), "list_models") {
			t.Errorf("requested %q/%q, got %v, %v", spec.Model, spec.Reasoning, language, err)
		}
	}
}

func TestTaskOverrideRefreshesSameModelCapabilities(t *testing.T) {
	s := testService(t)
	parent := &taskModelFixture{entry: relay.Model{ID: "main", Efforts: []string{"high"}}}
	useModelCatalog(t, s, relay.Model{ID: "main", InternalEnabled: true, Efforts: []string{"low", "high", "max"}})
	j := job{account: "one", runtimeMode: core.Ultra}
	for _, tc := range []struct {
		spec tool.TaskSpec
		want string
	}{
		{tool.TaskSpec{}, "high"},
		{tool.TaskSpec{Model: "main"}, "max"},
		{tool.TaskSpec{Reasoning: "low"}, "low"},
	} {
		language, effort, err := s.selectTaskModel(t.Context(), j, parent, tc.spec)
		if err != nil {
			t.Fatal(err)
		}
		levels := language.(interface{ ReasoningLevels() []string }).ReasoningLevels()
		if effort != tc.want || !slices.Contains(levels, effort) {
			t.Errorf("got %q with levels %v, want support for %q", effort, levels, tc.want)
		}
	}
}

func TestParallelTaskModelsAndFollowup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	s := testService(t)
	chat := ordinaryTest(t, s)
	models := captureTaskModels(t, s,
		relay.Model{ID: "parent", InternalEnabled: true, Efforts: []string{"high"}},
		relay.Model{ID: "fast", InternalEnabled: true, Efforts: []string{"low", "high"}},
		relay.Model{ID: "review", InternalEnabled: true, Efforts: []string{"max"}},
	)
	models["parent"].reply = func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return knowledgeFixtureCall(t, "spawn_agent", map[string]any{
				"task_name": "lookup", "role": "researcher", "message": "Look up the data.", "model": "fast", "reasoning": "max",
			}), nil
		case 2:
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "lookup", ToolCallName: "spawn_agent",
					ToolCallInput: `{"task_name":"lookup","role":"researcher","message":"Look up the data.","model":"fast","reasoning":"low"}`},
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "review", ToolCallName: "spawn_agent",
					ToolCallInput: `{"task_name":"audit","role":"reviewer","message":"Audit the report.","model":"review"}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		case 3:
			return knowledgeFixtureCall(t, "wait_agent", map[string]any{"target": "lookup"}), nil
		case 4:
			return knowledgeFixtureCall(t, "followup_task", map[string]any{"target": "lookup", "message": "Check the date."}), nil
		}
		return residentTextStream("Done."), nil
	}
	started := map[string]chan struct{}{"fast": make(chan struct{}), "review": make(chan struct{})}
	for name, other := range map[string]string{"fast": "review", "review": "fast"} {
		models[name].reply = func(ctx context.Context, _ model.Call, step int) (model.StreamResponse, error) {
			if step == 1 {
				close(started[name])
				select {
				case <-started[other]:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return residentTextStream("Checked."), nil
		}
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{
		Text: "Delegate two checks", Selection: &ModelSelection{Alias: "parent", RuntimeMode: core.Ultra},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(models["fast"].calls) != 2 || len(models["review"].calls) != 1 {
		t.Fatalf("expected a lookup, follow-up and review, got %d fast and %d review requests", len(models["fast"].calls), len(models["review"].calls))
	}
	for alias, want := range map[string]string{"parent": "high", "fast": "low", "review": "max"} {
		for _, call := range models[alias].calls {
			if level := call.ProviderOptions.ReasoningEffort; level == nil || string(*level) != want {
				t.Errorf("%s did not retain %s effort", alias, want)
			}
		}
	}
	result := questionTestResults(models["parent"].calls[1])["spawn_agent-fixture"]
	failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result)
	if !ok || !strings.Contains(failure.Error.Error(), "list_models") {
		t.Fatalf("invalid override did not return a recoverable error: %+v", result)
	}
	requirePromptText(t, promptLayerText(models["fast"].calls[1], model.MessageRoleUser), "Check the date.")
}

func TestListModelsLimitAndInvalidCursor(t *testing.T) {
	models := make([]relay.Model, 31)
	for i := range models {
		models[i].ID = fmt.Sprintf("model-%02d", i)
	}
	service := &Service{ListModels: func(context.Context, string) ([]relay.Model, string, error) { return models, "", nil }}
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
			t.Fatalf("list_models(%s) returned %d entries and cursor %q", test.input, len(page.Models), page.NextCursor)
		}
	}
	_, err := service.listModelsTool("one").Run(context.Background(), model.ToolCall{Name: "list_models", Input: `{"cursor":"invalid!"}`})
	if !errors.Is(err, ErrInvalid) {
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
			s := testService(t)
			routing := &relay.Service{ModelDemo: true}
			s.ListModels, s.SelectModel = routing.Models, routing.SelectModel
			chat := ordinaryTest(t, s)
			run := s.run
			switch kind {
			case "resident":
				var err error
				chat, err = s.Clara.Ensure(ctx, "one")
				if err != nil {
					t.Fatal(err)
				}
				run = func(ctx context.Context, j job) error {
					return s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply)
				}
			case "plan":
				if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			capture := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					return knowledgeFixtureCall(t, "list_models", map[string]any{}), nil
				case 2:
					return knowledgeFixtureCall(t, "subagent_task", map[string]any{
						"task_name": "catalog_research", "role": "researcher", "message": "Check the task.", "model": "demo", "reasoning": "low",
					}), nil
				case 3:
					return residentTextStream("Checked."), nil
				}
				return residentTextStream(""), nil
			}}
			s.Model = capture
			submitTest(t, s, chat.ID, "Inspect with a researcher", "steer")
			if err := run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(capture.calls) != 4 {
				t.Fatalf("expected catalog, delegation, researcher and resumed requests, got %d", len(capture.calls))
			}
			for i, call := range capture.calls {
				if promptTool(call, "list_models") != (i != 2) {
					t.Fatalf("unexpected catalog visibility on request %d", i)
				}
			}
			requirePromptText(t, requireDeveloperPrefix(t, capture.calls[0]), "consult list_models only when needed", "Explicit reasoning takes precedence")
			requirePromptText(t, memoryToolResult(t, capture.calls[1], "list_models"), `"alias":"demo"`, `"level":"low"`)
			if effort := capture.calls[2].ProviderOptions.ReasoningEffort; effort == nil || *effort != "low" {
				t.Fatalf("child did not receive requested reasoning level: %v", effort)
			}
		})
	}
}
