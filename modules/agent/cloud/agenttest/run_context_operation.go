package agenttest

import (
	"context"
	"errors"

	"clara/internal/selected/agent/cloud/demo"
	"clara/pkg/model"
)

type GatedContextSummary struct {
	CapturedPromptModel
	Entered  chan struct{}
	Release  chan struct{}
	Attempts int
	Fail     bool
	Overflow bool
}

func (*GatedContextSummary) ModelLimits() (int64, int64, []string) {
	return 32000, 100, []string{"text"}
}

func (m *GatedContextSummary) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	m.Attempts++
	if !demo.DemoSummaryRequest(call) || m.Attempts > 1 && !m.Overflow || m.Attempts > 2 {
		return nil, errors.New("unexpected generation request")
	}
	if m.Attempts == 2 {
		return demo.DemoText("compressed handoff"), nil
	}
	close(m.Entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.Release:
		if m.Fail {
			return nil, errors.New("summary generation failed")
		}
		if m.Overflow {
			return nil, &model.ProviderError{Message: "fixture context overflow", ContextTooLargeErr: true}
		}
		return demo.DemoText("compressed handoff"), nil
	}
}
