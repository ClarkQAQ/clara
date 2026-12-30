package checkpoint

import (
	"encoding/json"
	"testing"

	"clara/pkg/core"
)

func TestCheckpointJSONExcludesLiveSuggestion(t *testing.T) {
	state := &State{
		Suggestion: &core.SuggestionSource{}, PromptWindow: json.RawMessage(`{"live":true}`),
		ContextVersion: 7, PrivateImage: true,
		Rewrite: &Rewrite{Prefix: 2, Operation: "fold"},
	}
	_, raw, err := marshalCheckpoint(state)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["Suggestion"] != nil || fields["PromptWindow"] != nil || fields["PrivateImage"] != nil || string(fields["Knowledge"]) != "true" {
		t.Fatalf("unexpected checkpoint fields: %s", raw)
	}
	var restored State
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Suggestion != nil || restored.ContextVersion != 8 || !restored.PrivateImage || restored.Rewrite == nil || restored.Rewrite.Operation != "fold" {
		t.Fatalf("unexpected restored checkpoint: %s", raw)
	}
}
