package tool_test

import (
	"clara/pkg/tool/internal/tooltest"

	"context"
	"encoding/json"
	"strings"
	"testing"

	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestFuncWithCallValidatesTypedMapsAndMetadata(t *testing.T) {
	var calls int
	item := tool.FuncWithCall(tool.Definition{Name: "labels", OutputSchema: tool.TextSchema()},
		func(_ context.Context, args map[string]string, call model.ToolCall) (tool.Result, error) {
			calls++
			return tool.TextResult(call.ID + "/" + args["key"]), nil
		})
	result, err := item.Run(t.Context(), model.ToolCall{ID: "abc", Input: `{"key":"value"}`})
	if err != nil || result.Content != "abc/value" {
		t.Fatalf("map input: %+v %v", result, err)
	}
	result, err = item.Run(t.Context(), model.ToolCall{Input: `{"key":42}`})
	if err != nil || calls != 1 || !result.IsError || strings.Contains(result.Content, "Allowed fields") {
		t.Fatalf("typed map validation: %+v %v, calls %d", result, err, calls)
	}
}

func TestFuncExplicitSchemaOverridesInferredMap(t *testing.T) {
	item := tool.Func(tool.Definition{Name: "labels", InputSchema: json.RawMessage(`{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}`)},
		func(context.Context, map[string]json.RawMessage) (tool.Result, error) {
			return tool.TextResult("ok"), nil
		})
	if result := tooltest.Call(t, item, map[string]int{"count": 1}); result.Content != "ok" {
		t.Fatalf("schema override: %+v", result)
	}
	if result := tooltest.Call(t, item, map[string]int{"extra": 1}); !result.IsError || !strings.Contains(result.Content, "Allowed fields: count") {
		t.Fatalf("expected actionable error: %+v", result)
	}
}
