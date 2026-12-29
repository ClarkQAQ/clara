package plan

import (
	"encoding/json"
	"strings"
	"testing"

	"clara/pkg/model"
)

func TestChecklistCanAppendStep65(t *testing.T) {
	store := &Memory{}
	update := UpdateTool(store)
	for _, tc := range []struct {
		count  int
		append bool
	}{{64, false}, {1, true}} {
		steps := make([]Step, tc.count)
		for i := range steps {
			steps[i] = Step{Step: strings.Repeat("检", 400), Status: "pending"}
		}
		body, _ := json.Marshal(Update{Steps: steps, Append: tc.append})
		result, err := update.Run(t.Context(), model.ToolCall{Input: string(body)})
		if err != nil || result.IsError {
			t.Fatalf("%s %v", result.Content, err)
		}
	}
	state, _ := store.GetPlan(t.Context())
	if len(state.Steps) != 65 {
		t.Fatalf("kept %d steps", len(state.Steps))
	}
}
