package tool

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/errs"
)

type PlanStep struct {
	Step   string `json:"step" description:"Nonblank action to perform."`
	Status string `json:"status" enum:"pending,in_progress,completed"`
}

type PlanState struct {
	Explanation string     `json:"explanation,omitempty"`
	Steps       []PlanStep `json:"plan"`
}

// PlanUpdate can update a checklist and record the outcome of an approved plan.
type PlanUpdate struct {
	Explanation string     `json:"explanation,omitempty"`
	Steps       []PlanStep `json:"plan,omitempty" description:"Replace the checklist, or omit to keep it."`
	Append      bool       `json:"append,omitempty" description:"Append this batch of steps to the existing checklist."`
	Status      string     `json:"status,omitempty" enum:"completed,blocked" description:"Requires summary. Complete only after verifying every step."`
	Summary     string     `json:"summary,omitempty" description:"Nonblank outcome or blocker when reporting status."`
}

type PlanStore interface {
	GetPlan(context.Context) (PlanState, error)
	SetPlan(context.Context, PlanState) error
}

type MemoryPlan struct {
	mu    sync.Mutex
	state PlanState
}

func (p *MemoryPlan) GetPlan(context.Context) (PlanState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.state
	state.Steps = slices.Clone(state.Steps)
	return state, nil
}

func (p *MemoryPlan) SetPlan(_ context.Context, state PlanState) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	state.Steps = slices.Clone(state.Steps)
	p.state = state
	return nil
}

const GetPlanDescription = "Read the execution checklist and any active approved plan."

func UpdatePlan(store PlanStore) Tool {
	return Func(Definition{
		Name: "update_plan", Effects: []Effect{EffectState}, OutputSchema: TextSchema(),
		Description: "Replace the checklist or append steps. Keep at most one step in progress.",
	}, func(ctx context.Context, input struct {
		Explanation string     `json:"explanation,omitempty"`
		Steps       []PlanStep `json:"plan"`
		Append      bool       `json:"append,omitempty" description:"Append instead of replacing the checklist."`
	}) (Result, error) {
		var state PlanState
		var err error
		if input.Append {
			state, err = store.GetPlan(ctx)
			if err != nil {
				return Result{}, err
			}
		}
		state, err = ValidatePlanUpdate(state, PlanUpdate{Explanation: input.Explanation, Steps: input.Steps, Append: input.Append})
		if err != nil {
			return Result{}, err
		}
		if err := store.SetPlan(ctx, state); err != nil {
			return Result{}, err
		}
		return TextResult("Plan updated."), nil
	})
}

func UpdateTrackedPlan(apply func(context.Context, PlanUpdate) error) Tool {
	return Func(Definition{
		Name: "update_plan", Effects: []Effect{EffectState}, OutputSchema: TextSchema(),
		Description: "Update the approved plan checklist or report its outcome. Keep at most one step in progress. Use blocked when progress needs input or an external change.",
	}, func(ctx context.Context, update PlanUpdate) (Result, error) {
		if err := apply(ctx, update); err != nil {
			return Result{}, err
		}
		return TextResult("Plan updated."), nil
	})
}

// ValidatePlanUpdate applies a typed update before the host checkpoints the plan.
func ValidatePlanUpdate(current PlanState, update PlanUpdate) (PlanState, error) {
	if update.Steps != nil {
		if update.Append {
			current.Steps = slices.Concat(current.Steps, update.Steps)
		} else {
			current.Steps = update.Steps
		}
	}
	if update.Explanation != "" {
		current.Explanation = update.Explanation
	}
	progress, err := validateChecklist(current)
	if err != nil {
		return PlanState{}, err
	}
	if progress > 1 {
		return PlanState{}, errs.New(errs.CodeInvalidArgument, "keep at most one step in progress")
	}
	switch update.Status {
	case "":
		return current, nil
	case "completed", "blocked":
		if strings.TrimSpace(update.Summary) == "" {
			return PlanState{}, errs.New(errs.CodeInvalidArgument, "status requires a nonblank summary")
		}
	default:
		return PlanState{}, errs.New(errs.CodeInvalidArgument, "invalid plan outcome")
	}
	if update.Status == "completed" && (len(current.Steps) == 0 || slices.ContainsFunc(current.Steps, func(step PlanStep) bool {
		return step.Status != "completed"
	})) {
		return PlanState{}, errs.New(errs.CodeInvalidArgument, "complete every plan step before reporting completion")
	}
	return current, nil
}

func validateChecklist(state PlanState) (int, error) {
	progress := 0
	for _, step := range state.Steps {
		if strings.TrimSpace(step.Step) == "" {
			return 0, errs.New(errs.CodeInvalidArgument, "plan[].step must be nonblank")
		}
		if step.Status == "in_progress" {
			progress++
		}
	}
	return progress, nil
}

func GetPlan(store PlanStore) Tool {
	return Func(Definition{Name: "get_plan", Description: "Read the execution checklist.", OutputSchema: ResultSchema[PlanState](), Effects: []Effect{EffectRead}, ParallelSafe: true},
		func(ctx context.Context, _ struct{}) (Result, error) {
			state, err := store.GetPlan(ctx)
			if err != nil {
				return Result{}, err
			}
			raw, err := json.Marshal(state)
			return TextResult(string(raw)), err
		})
}

// PlanExploration authorizes investigation and delegation without enabling write tools.
func PlanExploration(ctx context.Context, info model.ToolInfo, call model.ToolCall) error {
	switch info.Effect {
	case EffectExecute:
		if TerminalTool(info.Name) || info.Name == "shell" {
			return ctx.Err()
		}
	case EffectState:
		if SubagentTool(info.Name) {
			return ctx.Err()
		}
		switch info.Name {
		case "pwd", "spawn_agent", "subagent_task", "send_message", "followup_task",
			"wait_agent", "interrupt_agent", "close_agent", "list_acp_sessions":
			return ctx.Err()
		}
	}
	return PlanOnly(ctx, info, call)
}

// PlanOnly restricts a turn to reads and user interaction.
func PlanOnly(ctx context.Context, info model.ToolInfo, _ model.ToolCall) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if info.Effect == EffectRead || info.Effect == EffectInteraction {
		return nil
	}
	return errs.New(errs.CodeForbidden, "this tool is unavailable in Plan Mode")
}

// PlanTools selects the tools allowed by the strict PlanOnly policy.
func PlanTools(items []core.AgentTool) []core.AgentTool {
	out := make([]core.AgentTool, 0, len(items))
	for _, tool := range items {
		if PlanOnly(context.Background(), tool.Info(), model.ToolCall{}) == nil {
			out = append(out, tool)
		}
	}
	return out
}
