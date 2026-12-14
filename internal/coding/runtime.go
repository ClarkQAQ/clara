package coding

import (
	"context"
	"errors"

	"clara/pkg/core/prompt"
	"clara/pkg/tool"
)

func (c *Conversation) turnRuntime(mode prompt.Mode, review bool, tracked *planRun) *tool.Runtime {
	runtime := &tool.Runtime{Mode: c.Store.Meta().RuntimeMode, Planning: mode == prompt.Plan, State: &tool.RuntimeState{}, Tasks: c.tasks}
	if review {
		runtime.Mode = ""
	}
	runtime.Emit = func(ctx context.Context, state tool.RuntimeState) error {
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
