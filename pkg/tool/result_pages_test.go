package tool_test

import (
	"context"
	"strings"
	"testing"

	"clara/pkg/model"
	toolapi "clara/pkg/tool"
)

func TestLargeToolPayloadHonorsOnlyExplicitLimits(t *testing.T) {
	type input struct {
		Text string `json:"text"`
	}
	body := strings.Repeat("x", 8<<20) + "尾"
	echo := toolapi.Func(toolapi.Definition{Name: "echo"}, func(_ context.Context, in input) (toolapi.Result, error) {
		return toolapi.TextResult(in.Text + in.Text), nil
	})
	got, err := echo.Run(t.Context(), model.ToolCall{Input: `{"text":"` + body + `"}`})
	if err != nil || got.IsError || got.Content != body+body {
		t.Fatalf("large inline result: %d bytes, %v", len(got.Content), err)
	}
	media := make([]byte, (16<<20)+1)
	for _, limit := range []int{0, len(media), len(media) - 1} {
		tool := toolapi.Func(toolapi.Definition{Name: "media", OutputLimit: limit}, func(context.Context, struct{}) (toolapi.Result, error) {
			return toolapi.MediaResult("image", media, "image/png"), nil
		})
		result, err := tool.Run(t.Context(), model.ToolCall{Input: "{}"})
		if err != nil || result.IsError != (limit == len(media)-1) || !result.IsError && len(result.Data) != len(media) {
			t.Fatalf("media limit %d, error %v: %v", limit, result.IsError, err)
		}
	}
}
