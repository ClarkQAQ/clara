// Package plan defines checklists and plan-mode tool authorization.
package plan

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"clara/pkg/core"
	"clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/catalog"
	"clara/pkg/util/errs"
)

type Step struct {
	Step   string `json:"step" description:"Nonblank action to perform."`
	Status string `json:"status" enum:"pending,in_progress,completed"`
}

type State struct {
	Explanation string `json:"explanation,omitempty"`
	Steps       []Step `json:"plan"`
}

// Update can update a checklist and record the outcome of an approved plan.
type Update struct {
	Explanation string `json:"explanation,omitempty"`
	Steps       []Step `json:"plan,omitempty" description:"Replace the checklist, or omit to keep it."`
	Append      bool   `json:"append,omitempty" description:"Append this batch of steps to the existing checklist."`
	Status      string `json:"status,omitempty" enum:"completed,blocked" description:"Requires summary. Complete only after verifying every step."`
	Summary     string `json:"summary,omitempty" description:"Nonblank outcome or blocker when reporting status."`
}

type Store interface {
	GetPlan(context.Context) (State, error)
	SetPlan(context.Context, State) error
}

type Memory struct {
	mu    sync.Mutex
	state State
}

func (p *Memory) GetPlan(context.Context) (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.state
	state.Steps = slices.Clone(state.Steps)
	return state, nil
}

func (p *Memory) SetPlan(_ context.Context, state State) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	state.Steps = slices.Clone(state.Steps)
	p.state = state
	return nil
}

const GetDescription = "Read the execution checklist and any active approved plan."

func UpdateTool(store Store) toolapi.Tool {
	return toolapi.Func(toolapi.Definition{
		Name: "clara__plan__update", Effects: []toolapi.Effect{toolapi.EffectState}, OutputSchema: toolapi.TextSchema(),
		Description: "Replace the checklist or append steps. Keep at most one step in progress.",
	}, func(ctx context.Context, input struct {
		Explanation string `json:"explanation,omitempty"`
		Steps       []Step `json:"plan"`
		Append      bool   `json:"append,omitempty" description:"Append instead of replacing the checklist."`
	}) (toolapi.Result, error) {
		var state State
		var err error
		if input.Append {
			state, err = store.GetPlan(ctx)
			if err != nil {
				return toolapi.Result{}, err
			}
		}
		state, err = Validate(state, Update{Explanation: input.Explanation, Steps: input.Steps, Append: input.Append})
		if err != nil {
			return toolapi.Result{}, err
		}
		if err := store.SetPlan(ctx, state); err != nil {
			return toolapi.Result{}, err
		}
		return toolapi.TextResult("Plan updated."), nil
	})
}

func UpdateTracked(apply func(context.Context, Update) error) toolapi.Tool {
	return toolapi.Func(toolapi.Definition{
		Name: "clara__plan__update", Effects: []toolapi.Effect{toolapi.EffectState}, OutputSchema: toolapi.TextSchema(),
		Description: "Update the approved plan checklist or report its outcome. Keep at most one step in progress. Use blocked when progress needs input or an external change.",
	}, func(ctx context.Context, update Update) (toolapi.Result, error) {
		if err := apply(ctx, update); err != nil {
			return toolapi.Result{}, err
		}
		return toolapi.TextResult("Plan updated."), nil
	})
}

// Validate applies a typed update before the host checkpoints the plan.
func Validate(current State, update Update) (State, error) {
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
		return State{}, err
	}
	if progress > 1 {
		return State{}, errs.New(errs.CodeInvalidArgument, "keep at most one step in progress")
	}
	switch update.Status {
	case "":
		return current, nil
	case "completed", "blocked":
		if strings.TrimSpace(update.Summary) == "" {
			return State{}, errs.New(errs.CodeInvalidArgument, "status requires a nonblank summary")
		}
	default:
		return State{}, errs.New(errs.CodeInvalidArgument, "invalid plan outcome")
	}
	if update.Status == "completed" && (len(current.Steps) == 0 || slices.ContainsFunc(current.Steps, func(step Step) bool {
		return step.Status != "completed"
	})) {
		return State{}, errs.New(errs.CodeInvalidArgument, "complete every plan step before reporting completion")
	}
	return current, nil
}

func validateChecklist(state State) (int, error) {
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

func Get(store Store) toolapi.Tool {
	return toolapi.Func(toolapi.Definition{Name: "clara__plan__get", Description: "Read the execution checklist.", OutputSchema: toolapi.ResultSchema[State](), Effects: []toolapi.Effect{toolapi.EffectRead}, ParallelSafe: true},
		func(ctx context.Context, _ struct{}) (toolapi.Result, error) {
			state, err := store.GetPlan(ctx)
			if err != nil {
				return toolapi.Result{}, err
			}
			raw, err := json.Marshal(state)
			return toolapi.TextResult(string(raw)), err
		})
}

// Exploration authorizes investigation and delegation without enabling write tools.
func Exploration(ctx context.Context, info model.ToolInfo, call model.ToolCall) error {
	switch info.Effect {
	case toolapi.EffectExecute:
		if catalog.Group(info.Name) == "terminal" || info.Name == "shell" {
			return ctx.Err()
		}
	case toolapi.EffectState:
		if strings.HasPrefix(info.Name, catalog.SubagentPrefix) {
			return ctx.Err()
		}
	}
	return Only(ctx, info, call)
}

// Only restricts a planning turn to reads and user interaction.
func Only(ctx context.Context, info model.ToolInfo, _ model.ToolCall) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if info.Effect == toolapi.EffectRead || info.Effect == toolapi.EffectInteraction {
		return nil
	}
	return errs.New(errs.CodeForbidden, "this tool is unavailable in Plan Mode")
}

// Tools selects tools allowed in strict plan mode.
func Tools(items []core.AgentTool) []core.AgentTool {
	out := make([]core.AgentTool, 0, len(items))
	for _, tool := range items {
		if Only(context.Background(), tool.Info(), model.ToolCall{}) == nil {
			out = append(out, tool)
		}
	}
	return out
}

type planModeKey struct{}

// WithMode supplies the host's current mode to delegated work.
func WithMode(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, planModeKey{}, enabled)
}

func InMode(ctx context.Context) bool {
	enabled, _ := ctx.Value(planModeKey{}).(bool)
	return enabled
}

func HasMode(ctx context.Context) bool { return ctx.Value(planModeKey{}) != nil }
