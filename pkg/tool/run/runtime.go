// Package run coordinates persistent execution, agent reports and verification.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/subagent"
	"clara/pkg/tool/verification"
	"clara/pkg/util/utf8util"
)

// State travels with the host checkpoint, never with provider options.
type State struct {
	Objective   string `json:"objective,omitempty"`
	Reports     string `json:"reports,omitempty"`
	WindowStart int64  `json:"window_start,omitempty"`
	WakeAt      int64  `json:"wake_at,omitempty"`
	Round       int    `json:"round,omitempty"`
	Phase       string `json:"phase,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

type Runtime struct {
	Mode     string
	Planning bool
	State    *State
	Tasks    *subagent.Scope
	Emit     func(context.Context, State) error
	Pending  func(context.Context) (bool, error)
	Plan     func() (status, criteria string, err error)
}

func (r *Runtime) Bind(call *core.AgentStreamCall) {
	if r.Mode != "" {
		call.BeforeFinish = r.review
	} else if r.Tasks != nil && call.BeforeFinish == nil {
		call.ReviewNeeded = r.Tasks.HasWork
		call.BeforeFinish = func(ctx context.Context, _ []model.Message, _ string) (core.FinishDecision, error) {
			return r.Tasks.JoinReports(ctx, r.collectReports, true)
		}
	}
}

func (r *Runtime) collectReports() string {
	if r.Tasks == nil {
		return ""
	}
	if r.Mode == "" {
		return r.Tasks.ReadMail(true)
	}
	mail := r.Tasks.ReadMail(false)
	if mail != "" {
		r.State.Reports += mail + "\n"
		if page, err := r.Tasks.PageReport(r.State.Reports); err == nil {
			r.State.Reports = page
		}
	}
	return mail
}

// PrepareStep reuses reports from a rejected request on context recovery.
// Mail received since that request belongs to the next step.
func (r *Runtime) PrepareStep(fragments []prompt.Fragment, history []model.Message, previous []prompt.Fragment, recovering bool) []prompt.Fragment {
	if !recovering {
		return r.Step(fragments, history)
	}
	for _, fragment := range previous {
		if fragment.Kind == "agent_reports" {
			fragments = append(fragments, fragment)
		}
	}
	return r.WithClock(fragments)
}

func (r *Runtime) Step(fragments []prompt.Fragment, history []model.Message) []prompt.Fragment {
	if r == nil {
		return fragments
	}
	if mail := r.collectReports(); mail != "" {
		fragments = append(fragments, prompt.Fragment{Role: model.MessageRoleUser, Kind: "agent_reports", Source: "task manager", Lifecycle: "step", Text: "New agent reports to integrate:\n" + mail})
	}
	if r.Mode == "" {
		return fragments
	}
	if r.State.Objective == "" {
		r.State.Objective = objective(history)
	}
	return r.WithClock(fragments)
}

func (r *Runtime) WithClock(fragments []prompt.Fragment) []prompt.Fragment {
	if r == nil || r.Mode != core.Persistent || r.Planning {
		return fragments
	}
	now := time.Now()
	start := time.UnixMilli(r.State.WindowStart)
	if r.State.WindowStart == 0 || now.Sub(start) >= 12*time.Hour {
		start = now
		r.State.WindowStart = now.UnixMilli()
	}
	text := fmt.Sprintf("Current time %s. Rolling 24-hour work window ends %s and refreshes after 12 hours. Review round %d.", now.Format(time.RFC3339), start.Add(24*time.Hour).Format(time.RFC3339), r.State.Round)
	return append(fragments, prompt.Fragment{Role: model.MessageRoleUser, Kind: "environment", Source: "runtime clock", Lifecycle: "step", Text: text})
}

func (r *Runtime) publish(ctx context.Context, phase, detail string) error {
	r.State.Phase, r.State.Detail = phase, utf8util.Excerpt(detail, 8192)
	if r.Emit != nil {
		event := *r.State
		event.Objective, event.Reports = "", ""
		return r.Emit(ctx, event)
	}
	return nil
}

func (r *Runtime) schedule(ctx context.Context, ms int64, reason string) error {
	if ms <= 0 {
		return errors.New("duration_ms must be positive")
	}
	if items, err := r.Tasks.List(ctx); err != nil {
		return err
	} else {
		for _, i := range items {
			if i.Status == "running" || i.Status == "starting" {
				return errors.New("collect active agents before sleeping")
			}
		}
	}
	r.State.WakeAt = time.Now().UnixMilli() + ms
	return r.publish(ctx, "waiting", reason)
}

func (r *Runtime) Sleep() tool.Tool {
	return tool.Func(tool.Definition{Name: "clara__runtime__sleep", OutputSchema: tool.TextSchema(), Description: "Collect active agents first. End the step and wait for the interval or new input.", Effects: []tool.Effect{tool.EffectState}}, func(ctx context.Context, in struct {
		DurationMS int64  `json:"duration_ms" minimum:"1" description:"Wait duration in milliseconds."`
		Reason     string `json:"reason" description:"Reason for waiting."`
	}) (tool.Result, error) {
		if err := r.schedule(ctx, in.DurationMS, in.Reason); err != nil {
			return tool.Result{}, err
		}
		return tool.TextResult("Wait scheduled. Check the current time and any new instructions before resuming."), nil
	})
}

func objective(history []model.Message) string {
	var goal strings.Builder
	for _, m := range history[prompt.ActiveTurn(history):] {
		if m.Role != model.MessageRoleUser || (m.Metadata != nil && m.Metadata.Kind == "context") {
			continue
		}
		for _, p := range m.Content {
			if text, ok := model.AsMessagePart[model.TextPart](p); ok {
				goal.WriteString(text.Text + "\n")
			}
		}
	}
	return goal.String()
}

func (r *Runtime) reviewBrief(history []model.Message, criteria, candidate string) string {
	var evidence strings.Builder
	goal := objective(history)
	if !strings.HasPrefix(goal, r.State.Objective) {
		goal = r.State.Objective + "\n" + goal
	}
	for _, m := range history[prompt.ActiveTurn(history):] {
		for _, part := range m.Content {
			switch v := part.(type) {
			case model.ToolCallPart:
				evidence.WriteString(v.ToolName + " " + v.Input + "\n")
			case model.ToolResultPart:
				if output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](v.Output); ok {
					evidence.WriteString(output.Text + "\n")
				}
				if output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](v.Output); ok {
					fmt.Fprintln(&evidence, output.Error)
				}
			}
		}
	}
	evidence.WriteString(r.State.Reports)
	log := evidence.String()
	return `Request:
` + goal + "\nCriteria:\n" + criteria + "\nRecent evidence:\n" + log + "\nProposed delivery:\n" + candidate
}

func (r *Runtime) verify(ctx context.Context, brief string) (verification.Verdict, error) {
	var v verification.Verdict
	r.State.Round++
	if err := r.publish(ctx, "verifying", ""); err != nil {
		return v, err
	}
	task, err := r.Tasks.SpawnVerifier(ctx, fmt.Sprintf("verification_%d", r.State.Round), brief)
	if err != nil {
		return verification.Verdict{}, err
	}
	defer r.Tasks.CloseTask(context.WithoutCancel(ctx), task.ID)
	for {
		result, err := r.Tasks.Wait(ctx, task.ID, 0)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			continue
		}
		if err != nil {
			return verification.Verdict{}, err
		}
		if result.Status != "completed" {
			return verification.Verdict{}, fmt.Errorf("verification %s: %s", result.Status, result.Error)
		}
		if err := json.Unmarshal([]byte(result.Result), &v); err != nil || v.Validate() != nil {
			return verification.Verdict{}, errors.New("independent verification returned no valid verdict")
		}
		return v, nil
	}
}

func (r *Runtime) review(ctx context.Context, history []model.Message, candidate string) (core.FinishDecision, error) {
	if r.Mode != core.Persistent || r.Planning {
		return r.Tasks.Join(ctx, history, candidate)
	}
	decision, err := r.Tasks.JoinReports(ctx, r.collectReports, false)
	if err != nil || decision.Feedback != "" {
		return decision, err
	}
	var criteria string
	if r.Plan != nil {
		var status string
		status, criteria, err = r.Plan()
		if err != nil {
			return decision, err
		}
		if status == "active" {
			decision.Feedback = "Complete the approved acceptance criteria and clara__plan__update with the outcome before delivering."
			return decision, nil
		}
	}
	check := func() (bool, error) {
		if r.Pending == nil {
			return false, nil
		}
		pending, err := r.Pending(ctx)
		if pending {
			decision.Feedback = "New user input arrived. Reconcile it before finishing."
		}
		return pending, err
	}
	if skip, err := check(); err != nil || skip {
		return decision, err
	}
	brief, err := core.PageOutput(ctx, r.reviewBrief(history, criteria, candidate))
	if err != nil {
		return decision, err
	}
	v, err := r.verify(ctx, brief)
	if err != nil {
		return decision, err
	}
	if skip, err := check(); err != nil || skip {
		return decision, err
	}
	switch v.Status {
	case "needs_work":
		decision.Feedback = "Independent verification found remaining work. Address it and verify again:\n" + v.Evidence
	case "waiting":
		decision.Feedback = "Recheck the external dependency after waking:\n" + v.Evidence
		return decision, r.schedule(ctx, v.DelayMS, v.Evidence)
	case "blocked":
		decision.Replacement = v.Evidence
	}
	return decision, r.publish(ctx, v.Status, v.Evidence)
}
