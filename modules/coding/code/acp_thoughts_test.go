package coding

import (
	"context"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

type thoughtModel struct{ DemoModel }

func (m thoughtModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	answer, err := m.DemoModel.Stream(ctx, call)
	if err != nil {
		return nil, err
	}
	return func(yield func(model.StreamPart) bool) {
		for _, part := range []model.StreamPart{
			{Type: model.StreamPartTypeReasoningStart, ID: "one"},
			{Type: model.StreamPartTypeReasoningDelta, ID: "one", Delta: "visible stream"},
			{Type: model.StreamPartTypeReasoningEnd, ID: "one"},
			{Type: model.StreamPartTypeReasoningStart, ID: "two"},
			{Type: model.StreamPartTypeReasoningEnd, ID: "two", ProviderMetadata: model.ProviderMetadata{ReasoningSummary: []string{"public summary"}}},
		} {
			if !yield(part) {
				return
			}
		}
		answer(yield)
	}, nil
}

func TestACPThoughtsKeepOnlyPublicSummary(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), thoughtModel{})
	finish(t, c, prompt.Execute, "task")
	turn, err := c.Store.ReadTurn(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(turn.Cells) != 3 || turn.Cells[0].Kind != session.ThoughtKind || turn.Cells[0].Text != "visible stream" ||
		turn.Cells[0].ThoughtStarted.IsZero() || turn.Cells[1].Text != "public summary" {
		t.Fatalf("unexpected terminal transcript: %+v", turn.Cells)
	}
	cells := turnView(turn, nil).Cells
	if len(cells) != 2 || cells[0].Text != "public summary" || cells[1].Text != "Demo response: task" {
		t.Fatalf("unexpected ACP transcript: %+v", cells)
	}
}
