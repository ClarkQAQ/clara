package relay

import (
	"encoding/json"
	"testing"
)

func TestPrivateResponseToolsAccumulateAndMatch(t *testing.T) {
	ctx := WithPrivateResponseTool(t.Context(), "image_view")
	combined := WithPrivateResponseTool(ctx, "calendar_get", "calendar_create")
	original, _ := ctx.Value(privateResponseToolKey{}).([]string)
	names, _ := combined.Value(privateResponseToolKey{}).([]string)

	image := json.RawMessage(`{"type":"function_call","name":"image_view"}`)
	calendar := json.RawMessage(`[{"type":"function_call","name":"calendar_create"}]`)
	ordinary := json.RawMessage(`{"type":"function_call","name":"read"}`)
	if !hasResponseTool(image, nil, names) || !hasResponseTool(nil, calendar, names) {
		t.Fatal("registered private response tool did not match")
	}
	if hasResponseTool(ordinary, nil, names) || hasResponseTool(nil, calendar, original) {
		t.Fatal("an unrelated response was marked private")
	}
}

func TestPrivateToolsInsideCodeMode(t *testing.T) {
	names := []string{"image_view"}
	for _, item := range []string{
		`{"type":"function_call","name":"codemode","arguments":"{\"code\":\"image(await tools.image_view(...))\"}"}`,
		`{"type":"custom_tool_call","name":"codemode","input":"image(await tools.image_view(...))"}`,
	} {
		if !hasResponseTool(json.RawMessage(item), nil, names) {
			t.Fatalf("missed private script: %s", item)
		}
	}
	if hasResponseTool(json.RawMessage(`{"type":"custom_tool_call","name":"codemode","input":"return 1"}`), nil, names) {
		t.Fatal("unrelated script marked private")
	}
}
