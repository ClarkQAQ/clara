package coding

import (
	"context"
	"errors"

	"clara/pkg/core/prompt"
	"clara/pkg/tool/run"
)

func (c *Conversation) turnRuntime(mode prompt.Mode, tracked *planRun) *run.Runtime {
	runtime := &run.Runtime{Mode: c.Store.Meta().RuntimeMode, Planning: mode == prompt.Plan, State: &run.State{}, Tasks: c.tasks}
	runtime.Emit = func(ctx context.Context, state run.State) error {
		if tracked != nil {
			if err := c.Store.ReviewPlan(ctx, tracked.Plan.ID, state.Phase, state.Detail); err != nil {
				return err
			}
		}
		return c.Session.CheckpointEvent(ctx, "runtime", state)
	}
	runtime.Plan = func() (string, string, error) {
		if tracked == nil {
			steps, err := c.plan.GetPlan(context.Background())
			return "", jsonText(steps), err
		}
		plan, checklist, ok := c.Store.TrackedPlan(tracked.Plan.ID)
		if !ok {
			return "", "", errors.New("approved plan is no longer available")
		}
		return plan.Status, tracked.document + "\n" + jsonText(checklist), nil
	}
	return runtime
}
