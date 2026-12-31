package agenttest

import (
	"testing"

	"clara/pkg/tool"
)

func KnowledgeFixtureTool(t *testing.T, items []tool.Tool, name string) tool.Tool {
	t.Helper()
	for _, item := range items {
		if item.Info().Name == name {
			return item
		}
	}
	t.Fatalf("missing tool %s", name)
	return nil
}
