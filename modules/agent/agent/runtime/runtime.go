package runtime

import (
	"cmp"
	"context"

	plantools "clara/internal/selected/chat/agent/plan"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/tool/run"
	"clara/pkg/tool/subagent"
)

func (s *Service) TurnRuntime(ctx context.Context, j turnstate.Job, state *checkpoint.State, tasks *subagent.Scope) *run.Runtime {
	if j.RuntimeMode != "" && state.Runtime == nil {
		state.Runtime = &run.State{}
	}
	runtime := &run.Runtime{Mode: j.RuntimeMode, Planning: j.InPlanMode(), State: state.Runtime, Tasks: tasks}
	runtime.Pending = func(ctx context.Context) (bool, error) {
		return chats.HasWaitingInput(ctx, s.DB.Client, j.Turn)
	}
	runtime.Emit = func(ctx context.Context, current run.State) error {
		if j.PlanID != "" {
			switch current.Phase {
			case "needs_work", "waiting":
				state.PlanOutcome, state.PlanSummary = "", ""
			case "blocked":
				state.PlanOutcome, state.PlanSummary = checkpoint.PlanBlocked, current.Detail
			}
		}
		return s.Events.EmitRunning(ctx, j, "runtime", host.PromptJSON(current))
	}
	runtime.Plan = func() (string, string, error) {
		if j.PlanID == "" {
			checklist, err := (plantools.Store{Events: s.Events, Job: j}).GetPlan(ctx)
			return "", host.PromptJSON(checklist), err
		}
		status := cmp.Or(state.PlanOutcome, "active")
		row, err := s.DB.ConversationPlan.Get(ctx, j.PlanID)
		if err != nil {
			return "", "", err
		}
		return status, row.Markdown + "\n" + string(row.Checklist), nil
	}
	return runtime
}
