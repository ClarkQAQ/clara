package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
)

func readModelCatalog(t *testing.T, service *Service, input string) modelCatalogPage {
	t.Helper()
	result, err := service.listModelsTool().Run(context.Background(), model.ToolCall{Name: "list_models", Input: input})
	if err != nil || result.IsError {
		t.Fatalf("list_models(%s): %+v, %v", input, result, err)
	}
	var page modelCatalogPage
	if err := json.Unmarshal([]byte(result.Content), &page); err != nil {
		t.Fatalf("list_models returned %q: %v", result.Content, err)
	}
	return page
}

func TestListModelsCatalogVisibilityAndPagination(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	routing := &relay.Service{DB: service.DB.For(db.Routing), Config: config.Env{Model: "a-env", ModelEndpoint: "https://model.test"}}
	service.ListModels = routing.Models
	for _, entry := range []relay.Model{
		{ID: "c-custom", DisplayName: "Custom", InternalEnabled: true, Efforts: []string{"high"}, ReasoningLevels: []relay.ReasoningLevel{{Level: "high", DisplayName: "Thorough"}}},
		{ID: "b-legacy", InternalEnabled: true, Efforts: []string{"low"}},
		{ID: "x-api", APIEnabled: true, Efforts: []string{"medium"}},
	} {
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := routing.DB.ExecContext(ctx, `INSERT INTO managed_models(id,config) VALUES(?,?)`, entry.ID, string(raw)); err != nil {
			t.Fatal(err)
		}
	}

	first := readModelCatalog(t, service, `{"limit":2}`)
	if len(first.Models) != 2 || first.Models[0].Alias != "a-env" || first.Models[1].Alias != "b-legacy" || first.DefaultAlias != "a-env" {
		t.Fatalf("unexpected first page: %+v", first)
	}
	if first.Models[0].ReasoningLevels == nil || len(first.Models[0].ReasoningLevels) != 0 ||
		!slices.Equal(first.Models[1].ReasoningLevels, []modelCatalogLevel{{Level: "low"}}) {
		t.Fatalf("unexpected reasoning levels: %+v", first.Models)
	}
	if decoded, err := base64.RawURLEncoding.DecodeString(first.NextCursor); err != nil || string(decoded) != "b-legacy" {
		t.Fatalf("unexpected cursor %q: %v", first.NextCursor, err)
	}
	if _, err := routing.DB.ExecContext(ctx, `DELETE FROM managed_models WHERE id=?`, "b-legacy"); err != nil {
		t.Fatal(err)
	}
	last := readModelCatalog(t, service, fmt.Sprintf(`{"limit":1,"cursor":%q}`, first.NextCursor))
	if len(last.Models) != 1 || last.Models[0].Alias != "c-custom" || last.Models[0].DisplayName != "Custom" ||
		!slices.Equal(last.Models[0].ReasoningLevels, []modelCatalogLevel{{Level: "high", DisplayName: "Thorough"}}) ||
		last.DefaultAlias != "a-env" || last.NextCursor != "" {
		t.Fatalf("unexpected last page: %+v", last)
	}

	routing.Config.ModelDemo = true
	demo := readModelCatalog(t, service, `{}`)
	if len(demo.Models) != 1 || demo.Models[0].Alias != "demo" || demo.DefaultAlias != "demo" || demo.NextCursor != "" ||
		!slices.Equal(demo.Models[0].ReasoningLevels, []modelCatalogLevel{{Level: "low"}, {Level: "medium"}, {Level: "high"}}) {
		t.Fatalf("unexpected demo catalog: %+v", demo)
	}
}

func TestListModelsLimitAndInvalidCursor(t *testing.T) {
	models := make([]relay.Model, 31)
	for i := range models {
		models[i].ID = fmt.Sprintf("model-%02d", i)
	}
	service := &Service{ListModels: func(context.Context) ([]relay.Model, string, error) { return models, "", nil }}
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
	_, err := service.listModelsTool().Run(context.Background(), model.ToolCall{Name: "list_models", Input: `{"cursor":"invalid!"}`})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("malformed cursor returned %v", err)
	}
	models = nil
	page := readModelCatalog(t, service, `{}`)
	if page.Models == nil || len(page.Models) != 0 || page.DefaultAlias != "" || page.NextCursor != "" {
		t.Fatalf("unexpected empty page: %+v", page)
	}
}

func TestListModelsToolIsResidentOnly(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	service.ListModels = (&relay.Service{Config: config.Env{ModelDemo: true}}).Models
	clara, err := service.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, service, clara.ID, "show model catalog", "steer")
	residentModel := &capturedPromptModel{}
	service.Model = residentModel
	if err := service.execute(ctx, nextJob(t, service, clara.ID), service.Clara.stream, service.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	if len(residentModel.calls) == 0 || !promptTool(residentModel.calls[0], "list_models") {
		t.Fatal("Clara's model request did not advertise list_models")
	}

	conversation := ordinaryTest(t, service)
	submitTest(t, service, conversation.ID, "inspect with researcher", "steer")
	ordinaryModel := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "catalog-child", ToolCallName: "subagent_task",
					ToolCallInput: `{"task_name":"catalog_research","role":"researcher","message":"Check the task."}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return residentTextStream("checked fixture"), nil
	}}
	service.Model = ordinaryModel
	if err := service.run(ctx, nextJob(t, service, conversation.ID)); err != nil {
		t.Fatal(err)
	}
	if len(ordinaryModel.calls) != 3 {
		t.Fatalf("expected ordinary, researcher, and resumed ordinary requests, got %d", len(ordinaryModel.calls))
	}
	for _, call := range ordinaryModel.calls {
		if promptTool(call, "list_models") {
			t.Fatal("list_models was exposed outside Clara")
		}
	}
}
