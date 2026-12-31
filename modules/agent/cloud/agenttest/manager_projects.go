package agenttest

import (
	"encoding/json"
	"maps"
	"testing"

	"clara/internal/selected/agent/cloud"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

func ProjectToolFixture(t *testing.T, s *agent.Service) func(string, map[string]any) tool.Result {
	t.Helper()
	j, _ := SupervisorTest(t, s)
	items := s.Tools.Management(j)
	return func(key string, value map[string]any) tool.Result {
		t.Helper()
		if key == "" {
			key = id.New("call")
		}
		args := maps.Clone(value)
		name := args["tool"].(string)
		delete(args, "tool")
		return InvokeCatalog(t, items, name, key, args)
	}
}

func ProjectToolValue[T any](t *testing.T, result tool.Result) T {
	t.Helper()
	var value T
	if result.IsError {
		t.Fatalf("tool returned error: %s", result.Content)
	}
	if err := json.Unmarshal([]byte(result.Content), &value); err != nil {
		t.Fatalf("decode tool result %q: %v", result.Content, err)
	}
	return value
}
