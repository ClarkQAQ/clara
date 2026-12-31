package coding

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/catalog"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestCodeToolCatalogContracts(t *testing.T) {
	var request model.Call
	c, _ := testHost(t, t.TempDir(), fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		request = call
		return demoText("Done"), nil
	}})
	finish(t, c, prompt.Execute, "Inspect")
	var direct, shared []string
	for _, item := range request.Tools {
		direct = append(direct, item.GetName())
	}
	for _, item := range request.ScriptTools {
		switch catalog.Mode(item.GetName()) {
		case catalog.Shared:
			shared = append(shared, item.GetName())
		case catalog.Script:
		default:
			t.Errorf("unexpected script tool %q", item.GetName())
		}
	}
	slices.Sort(direct)
	slices.Sort(shared)
	if !slices.Equal(direct, []string{"codemode", "edit", "handoff", "read", "shell", "view", "write"}) {
		t.Errorf("direct tools = %v", direct)
	}
	if !slices.Equal(shared, []string{"edit", "read", "shell", "view", "write"}) {
		t.Errorf("shared tools = %v", shared)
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

func TestHistoryToolArguments(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	for _, tc := range []struct {
		item           model.AgentTool
		input, problem string
	}{
		{c.messageSearch(), `{"query":"x","cursor":{"turnId":"t","sessionId":"s"},"occurrences":true}`, "cursor cannot be used"},
		{c.messageSearch(), `{"query":"x","cursor":{"turnId":"t","sessionId":"s"},"after":{"turnId":"t","sequence":1,"offset":0}}`, "cursor cannot be used"},
		{c.messageSearch(), `{"query":"x","after":{"turnId":"t","sequence":1,"offset":0}}`, "nextOccurrence"},
		{c.messageRead(), `{"anchor":{"turnId":"t","sequence":1,"offset":-1}}`, "offset"},
	} {
		got := runSearchTool(t, tc.item, tc.input)
		if !got.IsError || !strings.Contains(got.Content, tc.problem) {
			t.Errorf("%s(%s) expected %q, got %q", tc.item.Info().Name, tc.input, tc.problem, got.Content)
		}
	}
}
