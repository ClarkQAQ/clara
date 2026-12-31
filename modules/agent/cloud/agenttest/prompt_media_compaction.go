package agenttest

import (
	"context"
	"encoding/json"
	"testing"

	"clara/internal/selected/agent/cloud/demo"
	"clara/pkg/model"
)

func PromptHistoryJSON(t *testing.T, history []model.Message) string {
	t.Helper()
	raw, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type MediaCompactionModel struct {
	demo.Fixture
	Capture func(model.Call)
}

func (m MediaCompactionModel) Generate(_ context.Context, call model.Call) (*model.Response, error) {
	m.Capture(call)
	return demo.DemoText("Old conversation summary."), nil
}

func (MediaCompactionModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return ResidentTextStream("internal reasoning prose"), nil
}
