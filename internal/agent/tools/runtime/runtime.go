package runtime

import (
	"context"

	"clara/internal/agent/checkpoint"
	chats "clara/internal/agent/conversation"
	"clara/internal/agent/host"
	plantools "clara/internal/agent/tools/plan"
	turnstate "clara/internal/agent/turn"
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
		status := state.PlanOutcome
		if status == "" {
			status = "active"
		}
		row, err := s.DB.ConversationPlan.Get(ctx, j.PlanID)
		if err != nil {
			return "", "", err
		}
		return status, row.Markdown + "\n" + string(row.Checklist), nil
	}
	return runtime
}
