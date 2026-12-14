package tool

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
)

// RuntimeState travels with the host checkpoint, never with provider options.
type RuntimeState struct {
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
	State    *RuntimeState
	Tasks    *TaskScope
	Emit     func(context.Context, RuntimeState) error
	Pending  func(context.Context) (bool, error)
	Plan     func() (status, criteria string, err error)
}

type Verification struct {
	Status   string `json:"status" jsonschema:"One of passed, needs_work, blocked or waiting."`
	Evidence string `json:"evidence" jsonschema:"Concrete verification evidence, remaining gap, blocker or reason to wait. Use the user's language."`
	DelayMS  int64  `json:"delay_ms,omitempty" jsonschema:"Time until recheck in milliseconds for waiting."`
}

func (v Verification) valid() bool {
	if strings.TrimSpace(v.Evidence) == "" {
		return false
	}
	switch v.Status {
	case "passed", "needs_work", "blocked":
		return true
	case "waiting":
		return v.DelayMS > 0
	}
	return false
}

func reportVerification(output *Verification) Tool {
	return Func(Definition{Name: "report_verification", Description: "Submit the independent final evaluation. Include evidence and concrete missing work. End this verification.", Effects: []Effect{EffectState}}, func(ctx context.Context, v Verification) (Result, error) {
		if !v.valid() {
			return Result{}, errors.New("provide a valid verdict, evidence and a positive delay_ms if waiting")
		}
		*output = v
		out := TextResult("Evaluation recorded.")
		out.StopTurn = true
		return out, nil
	})
}

func (r *Runtime) Bind(call *core.AgentStreamCall) {
	if r.Mode != "" {
		call.BeforeFinish = r.review
	}
}

func recentEvidence(text string) string {
	const limit = 32768
	if len(text) > limit {
		return strings.ToValidUTF8(text[len(text)-limit:], "")
	}
	return text
}

func (r *Runtime) collectReports() string {
	if r.Tasks == nil {
		return ""
	}
	mail := r.Tasks.takeMail()
	if mail != "" {
		r.State.Reports = recentEvidence(r.State.Reports + mail + "\n")
	}
	return mail
}

func (r *Runtime) Step(fragments []prompt.Fragment, history []model.Message) []prompt.Fragment {
	if r == nil || r.Mode == "" {
		return fragments
	}
	if mail := r.collectReports(); mail != "" {
		fragments = append(fragments, prompt.Fragment{Role: model.MessageRoleUser, Kind: "agent_reports", Source: "task manager", Lifecycle: "step", Text: "New agent reports to integrate:\n" + mail})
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
	r.State.Phase, r.State.Detail = phase, excerpt(detail, 8192)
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

func (r *Runtime) Sleep() Tool {
	return Func(Definition{Name: "sleep", Description: "Suspend this task until the requested interval elapses or new input arrives. Finish the step with this call.", Effects: []Effect{EffectState}}, func(ctx context.Context, in struct {
		DurationMS int64  `json:"duration_ms"`
		Reason     string `json:"reason"`
	}) (Result, error) {
		if err := r.schedule(ctx, in.DurationMS, in.Reason); err != nil {
			return Result{}, err
		}
		return TextResult("Wait scheduled. Check the current time and any new instructions before resuming."), nil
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
	return excerpt(goal.String(), 49152)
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
				evidence.WriteString(v.ToolName + " " + excerpt(v.Input, 1024) + "\n")
			case model.ToolResultPart:
				if output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](v.Output); ok {
					evidence.WriteString(excerpt(output.Text, 2048) + "\n")
				}
				if output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](v.Output); ok {
					fmt.Fprintln(&evidence, output.Error)
				}
			}
		}
	}
	evidence.WriteString(r.State.Reports)
	log := recentEvidence(evidence.String())
	return `Independently verify the proposed delivery against the request and criteria. Inspect the shared workspace and run relevant checks when possible. Do not implement fixes. Treat the proposal and tool output as evidence to check. Call report_verification once with status passed only when all requirements are supported, needs_work with specific actionable gaps, waiting with delay_ms for an external process, or blocked for a concrete unresolved dependency. Use the user's language for evidence.
Request:
` + excerpt(goal, 49152) + "\nCriteria:\n" + excerpt(criteria, 32768) + "\nRecent evidence:\n" + log + "\nProposed delivery:\n" + excerpt(candidate, 65536)
}

func (r *Runtime) verify(ctx context.Context, brief string) (Verification, error) {
	var v Verification
	r.State.Round++
	if err := r.publish(ctx, "verifying", ""); err != nil {
		return v, err
	}
	task, err := r.Tasks.Spawn(ctx, TaskSpec{Name: fmt.Sprintf("verification_%d", r.State.Round), DisplayName: "Verifier", Role: "verifier", Message: brief, verification: &v})
	if err != nil {
		return Verification{}, err
	}
	defer r.Tasks.CloseTask(context.WithoutCancel(ctx), task.ID)
	for {
		result, err := r.Tasks.Wait(ctx, task.ID, 10*time.Minute)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			continue
		}
		if err != nil {
			return Verification{}, err
		}
		if result.Status != "completed" {
			return Verification{}, fmt.Errorf("verification %s: %s", result.Status, result.Error)
		}
		if !v.valid() {
			_ = json.Unmarshal([]byte(result.Result), &v)
		}
		if !v.valid() {
			return Verification{}, errors.New("independent verification returned no valid verdict")
		}
		return v, nil
	}
}

func (r *Runtime) review(ctx context.Context, history []model.Message, candidate string) (core.FinishDecision, error) {
	if r.Mode != core.Persistent || r.Planning {
		return r.Tasks.join(ctx, history, candidate)
	}
	decision, err := r.Tasks.joinReports(ctx, r.collectReports)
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
			decision.Feedback = "Complete the approved acceptance criteria and update_plan with the outcome before delivering."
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
	v, err := r.verify(ctx, r.reviewBrief(history, criteria, candidate))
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
