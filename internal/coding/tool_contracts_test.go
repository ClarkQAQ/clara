package coding

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"clara/internal/setting"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestCodeToolCatalogContracts(t *testing.T) {
	var request model.Call
	c, _ := testHost(t, t.TempDir(), fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		request = call
		return demoText("Done"), nil
	}})
	finish(t, c, prompt.Execute, "Inspect")
	if len(request.ScriptTools) == 0 {
		t.Fatal("missing script catalog")
	}
	for _, item := range append(slices.Clone(request.ScriptTools), request.Tools...) {
		info, ok := item.(model.FunctionTool)
		if !ok || info.InputSchema["type"] != "object" || info.Description == "" {
			t.Fatalf("incomplete definition for %s", item.GetName())
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(info.OutputSchema, &schema); err != nil {
			t.Errorf("%s output: %v", info.Name, err)
		} else if _, err := schema.Resolve(nil); err != nil {
			t.Errorf("%s cannot resolve output: %v", info.Name, err)
		}
	}
	for _, profile := range []setting.Model{{}, {InputModalities: []string{"text"}}} {
		items := c.configureTools(c.items, profile)
		for _, item := range items {
			info := item.Info()
			if info.Name == "read" && (string(info.OutputSchema) != `{"type":"string"}` || strings.Contains(info.Description, "image block")) {
				t.Errorf("read must return text, got %s %s", info.Description, info.OutputSchema)
			}
		}
		if strings.Contains(core.CodeModeSection(items), "image(await tools.read") {
			t.Error("script guidance recommended read for images")
		}
	}
}

func TestHistoryAndReviewToolArguments(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	for _, tc := range []struct {
		item           model.AgentTool
		input, problem string
	}{
		{c.messageSearch(), `{"query":"x","cursor":{"turnId":"t","sessionId":"s"},"occurrences":true}`, "cursor cannot be used"},
		{c.messageSearch(), `{"query":"x","cursor":{"turnId":"t","sessionId":"s"},"after":{"turnId":"t","sequence":1,"offset":0}}`, "cursor cannot be used"},
		{c.messageSearch(), `{"query":"x","after":{"turnId":"t","sequence":1,"offset":0}}`, "nextOccurrence"},
		{c.messageRead(), `{"anchor":{"turnId":"t","sequence":1,"offset":-1}}`, "offset"},
		{c.Workspace.reviewTool(), `{"kind":"staged","offset":16777217}`, "maximum"},
	} {
		got := runSearchTool(t, tc.item, tc.input)
		if !got.IsError || !strings.Contains(got.Content, tc.problem) {
			t.Errorf("%s(%s) expected %q, got %q", tc.item.Info().Name, tc.input, tc.problem, got.Content)
		}
	}
}
