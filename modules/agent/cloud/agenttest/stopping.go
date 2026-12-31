package agenttest

import (
	"context"
	"testing"
	"time"

	"clara/internal/selected/agent/cloud/demo"
	"clara/pkg/model"
)

type StoppingModel struct {
	demo.Fixture
	Entered chan context.Context
	Release <-chan struct{}
}

func (m *StoppingModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	m.Entered <- ctx
	<-m.Release
	return m.Fixture.Stream(ctx, call)
}

func (m *StoppingModel) Generate(ctx context.Context, _ model.Call) (*model.Response, error) {
	m.Entered <- ctx
	<-m.Release
	return demo.DemoText("discarded summary"), nil
}

func (*StoppingModel) ModelLimits() (int64, int64, []string) {
	return 60000, 100, []string{"text"}
}

func WaitStoppingModel(t *testing.T, m *StoppingModel) context.Context {
	t.Helper()
	select {
	case ctx := <-m.Entered:
		return ctx
	case <-time.After(5 * time.Second):
		t.Fatal("model never started")
		return nil
	}
}

func WaitStoppingCancellation(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("stop never canceled the model context")
	}
}
