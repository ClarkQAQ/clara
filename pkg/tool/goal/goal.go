// Package goal tracks progress and usage for a user objective.
package goal

import (
	"context"
	"strings"
	"sync"

	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

type Status string

const (
	Active    Status = "active"
	Paused    Status = "paused"
	Completed Status = "completed"
	Blocked   Status = "blocked"
	Exhausted Status = "budget_exhausted"
)

type State struct {
	Objective               string
	Status                  Status
	TokenBudget, TokensUsed int64
	TurnBudget, TurnsUsed   int
	Summary                 string
	Blocker                 string
	BlockerTurns            int
	LastBlockerTurn         int
}

type Goal struct {
	mu    sync.Mutex
	state State
	save  func(State) error
}

// New restores state and saves changes before making them visible. The
// optional save callback is serialized and must not call back into the Goal.
func New(state State, save func(State) error) *Goal {
	return &Goal{state: state, save: save}
}

func (g *Goal) State() State {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state
}

// Start records an explicitly requested objective. A zero token or turn budget is unlimited.
func (g *Goal) Start(objective string, tokens int64, turns int) error {
	return g.start(objective, tokens, turns, false)
}

// Replace starts a fresh objective after the host has stopped any previous run.
func (g *Goal) Replace(objective string, tokens int64, turns int) error {
	return g.start(objective, tokens, turns, true)
}

func (g *Goal) start(objective string, tokens int64, turns int, replace bool) error {
	if ValidateObjective(objective) != nil || tokens < 0 || turns < 0 {
		return errs.ErrConflict
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !replace && (g.state.Status == Active || g.state.Status == Paused) {
		return errs.ErrBusy
	}
	return g.commit(State{Objective: strings.TrimSpace(objective), Status: Active, TokenBudget: tokens, TurnBudget: turns})
}

// ValidateObjective checks an objective before the host stops work to replace it.
func ValidateObjective(objective string) error {
	if size := len(strings.TrimSpace(objective)); size == 0 || size > 8192 {
		return errs.New(errs.CodeInvalidArgument, "goal objective must contain 1 to 8192 bytes")
	}
	return nil
}

func (g *Goal) Cancel() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.commit(State{})
}

func (g *Goal) Pause() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state.Status != Active {
		return errs.ErrConflict
	}
	next := g.state
	next.Status = Paused
	return g.commit(next)
}

func (g *Goal) Resume() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state.Status != Paused && g.state.Status != Blocked {
		return errs.ErrConflict
	}
	next := g.state
	next.Status = Active
	next.Blocker, next.BlockerTurns, next.LastBlockerTurn = "", 0, 0
	return g.commit(next)
}

// Block records a terminal execution failure. A goal that already stopped is
// left in its current state.
func (g *Goal) Block(summary string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state.Status != Active {
		return nil
	}
	summary = strings.TrimSpace(summary)
	if summary == "" || len(summary) > 4096 {
		return errs.ErrConflict
	}
	next := g.state
	next.Status, next.Summary, next.Blocker = Blocked, summary, summary
	return g.commit(next)
}

// Advance reserves the next automatic continuation if budget remains.
func (g *Goal) Advance() (State, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	next := g.state
	if next.Status != Active {
		return next, false, nil
	}
	if next.TurnBudget > 0 && next.TurnsUsed >= next.TurnBudget {
		next.Status = Exhausted
		err := g.commit(next)
		return g.state, false, err
	}
	next.TurnsUsed++
	err := g.commit(next)
	return g.state, err == nil, err
}

// NextTurn returns continuation input for an in-memory goal. Hosts that persist
// goals should use Advance to handle write errors.
func (g *Goal) NextTurn() []model.Message {
	state, ok, _ := g.Advance()
	if !ok {
		return nil
	}
	return []model.Message{model.NewUserMessage("Continue the active goal: " + state.Objective)}
}

// RecordUsage records actual provider usage and stops future work at the budget.
func (g *Goal) RecordUsage(usage model.Usage) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	next := g.state
	if next.Status != Active {
		return nil
	}
	count := usage.TotalTokens
	if count <= 0 {
		count = usage.InputTokens + usage.OutputTokens
	}
	next.TokensUsed += max(count, 0)
	if next.TokenBudget > 0 && next.TokensUsed >= next.TokenBudget {
		next.Status = Exhausted
	}
	return g.commit(next)
}

// Charge records provider usage for an in-memory goal. Hosts that persist goals
// should use RecordUsage to handle write errors.
func (g *Goal) Charge(usage model.Usage) {
	_ = g.RecordUsage(usage)
}

func (g *Goal) commit(next State) error {
	if next == g.state {
		return nil
	}
	if g.save != nil {
		if err := g.save(next); err != nil {
			return err
		}
	}
	g.state = next
	return nil
}

func (g *Goal) Get() tool.Tool {
	return tool.Func(tool.Definition{Name: "get_goal", OutputSchema: tool.ResultSchema[State](), Description: "Read the objective, status, token and turn budgets and usage. A zero budget is unlimited.", Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true},
		func(context.Context, struct{}) (tool.Result, error) {
			return tool.JSONResult(g.State())
		})
}

func (g *Goal) Update() tool.Tool {
	return tool.Func(tool.Definition{Name: "update_goal", OutputSchema: tool.TextSchema(), Description: "Record verified completion or a concrete blocker for the active goal.", Effects: []tool.Effect{tool.EffectState}},
		func(_ context.Context, input struct {
			Status  string `json:"status" enum:"completed,blocked"`
			Summary string `json:"summary" description:"Outcome or blocker, 1 to 4096 UTF-8 bytes after trimming."`
		}) (tool.Result, error) {
			summary := strings.TrimSpace(input.Summary)
			if summary == "" || len(summary) > 4096 {
				return tool.Result{}, errs.New(errs.CodeInvalidArgument, "summary must contain 1 to 4096 UTF-8 bytes after trimming")
			}
			g.mu.Lock()
			defer g.mu.Unlock()
			next := g.state
			if next.Status != Active {
				return tool.Result{}, errs.Wrap(errs.CodeConflict, "update_goal requires an active goal. Check get_goal first", errs.ErrConflict)
			}
			next.Summary = summary
			message := "Blocker recorded. Continue any independent work."
			if input.Status == "completed" {
				next.Status = Completed
				message = "Goal completed."
			} else {
				if next.Blocker != summary || next.LastBlockerTurn+1 != next.TurnsUsed && next.LastBlockerTurn != next.TurnsUsed {
					next.Blocker, next.BlockerTurns = summary, 0
				}
				if next.LastBlockerTurn != next.TurnsUsed || next.BlockerTurns == 0 {
					next.LastBlockerTurn = next.TurnsUsed
					next.BlockerTurns++
				}
				if next.BlockerTurns >= 3 {
					next.Status = Blocked
					message = "Goal blocked."
				}
			}
			if err := g.commit(next); err != nil {
				return tool.Result{}, err
			}
			return tool.TextResult(message), nil
		})
}
