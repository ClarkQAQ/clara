package models

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"clara/pkg/model"
	"clara/pkg/tool/internal/tooltest"
)

func TestListOrdersAndResumesWithoutChangingCatalog(t *testing.T) {
	source := []Option{{Alias: "模型"}, {Alias: "b"}, {Alias: "a"}}
	invalid := errors.New("bad input")
	list := List(func(context.Context) ([]Option, string, error) { return source, "模型", nil }, invalid)
	cursor := ""
	for i, alias := range []string{"a", "b", "模型"} {
		result := tooltest.Call(t, list, map[string]any{"cursor": cursor, "limit": 1})
		var page Page
		if err := json.Unmarshal([]byte(result.Content), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Models) != 1 || page.Models[0].Alias != alias || page.DefaultAlias != "模型" || (page.NextCursor == "") != (i == 2) {
			t.Fatalf("page %d: %s", i, result.Content)
		}
		cursor = page.NextCursor
	}
	if source[0].Alias != "模型" {
		t.Fatal("mutated host catalog")
	}
	if _, err := list.Run(t.Context(), model.ToolCall{Input: `{"cursor":"!"}`}); !errors.Is(err, invalid) {
		t.Fatalf("invalid cursor: %v", err)
	}
}
