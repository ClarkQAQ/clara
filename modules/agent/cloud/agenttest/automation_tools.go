package agenttest

import (
	"encoding/json"
	"testing"

	"clara/pkg/model"
	"clara/pkg/tool"
)

func InvokeCatalog(t *testing.T, items []tool.Tool, name, key string, in any) tool.Result {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Info().Name == name {
			out, err := item.Run(t.Context(), model.ToolCall{ID: key, Name: name, Input: string(raw)})
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
	}
	t.Fatalf("missing tool %s", name)
	return tool.Result{}
}
