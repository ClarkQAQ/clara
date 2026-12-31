package agenttest

import (
	"context"

	"clara/internal/selected/settings/cloud"
	"clara/pkg/model"
)

type CompactionModel struct {
	CapturedPromptModel
	Limits    runtimesettings.ModelLimits
	Summarize func(context.Context, model.Call) (*model.Response, error)
}

func (*CompactionModel) ModelLimits() (int64, int64, []string) { return 128000, 4096, nil }

func (m *CompactionModel) ImageLimits() runtimesettings.ModelLimits { return m.Limits }

func (m *CompactionModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	return m.Summarize(ctx, call)
}
