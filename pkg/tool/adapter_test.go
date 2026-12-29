package tool_test

import (
	"context"
	"reflect"
	"testing"

	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestWithRunPreservesDeclarationAndInvocation(t *testing.T) {
	original := tool.Func(tool.Definition{Name: "example", Description: "Show a result.", Effects: []tool.Effect{tool.EffectRead}}, func(context.Context, struct{}) (tool.Result, error) {
		t.Fatal("unexpected original invocation")
		return tool.Result{}, nil
	})
	wrapped := tool.WithRun(original, func(_ context.Context, call model.ToolCall) (tool.Result, error) {
		return tool.JSONResult(map[string]string{"id": call.ID})
	})
	if !reflect.DeepEqual(wrapped.Info(), original.Info()) {
		t.Fatal("changed tool declaration")
	}
	result, err := wrapped.Run(t.Context(), model.ToolCall{ID: "example-1"})
	if err != nil || result.Content != `{"id":"example-1"}` || result.ScriptValue != nil {
		t.Fatalf("%+v %v", result, err)
	}
	if _, err := tool.JSONResult(make(chan int)); err == nil {
		t.Fatal("unencodable JSON result accepted")
	}
}
