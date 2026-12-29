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
	Status   string `json:"status" enum:"passed,needs_work,blocked,waiting"`
	Evidence string `json:"evidence" description:"Nonblank evidence, gap, blocker or reason to wait in the user's language."`
	DelayMS  int64  `json:"delay_ms,omitempty" description:"Required and positive for waiting. Milliseconds until recheck, ignored otherwise."`
}

func (v Verification) validate() error {
	if strings.TrimSpace(v.Evidence) == "" {
		return errors.New("evidence must include the verification result or blocker")
	}
	switch v.Status {
	case "passed", "needs_work", "blocked":
	case "waiting":
		if v.DelayMS <= 0 {
			return errors.New("status waiting requires a positive delay_ms in milliseconds")
		}
	default:
		return errors.New("status must be passed, needs_work, blocked or waiting")
	}
	return nil
}

const verificationToolName = "report_verification"

func reportVerification() Tool {
	return Func(Definition{Name: verificationToolName, OutputSchema: TextSchema(), Description: "Submit the independent final evaluation. Include evidence and concrete missing work. End this verification.", Effects: []Effect{EffectState}}, func(ctx context.Context, v Verification) (Result, error) {
		if err := v.validate(); err != nil {
			return Result{}, err
		}
		out := model.WithResponseMetadata(TextResult("Evaluation recorded."), v)
		out.StopTurn = true
		return out, nil
	})
}

const verificationInstructions = "Independently check the proposal against the request and criteria. Inspect relevant evidence and run checks. Do not implement fixes. Follow read_output cursors for the full brief. " +
	"In codemode, finish with return await tools.report_verification({status, evidence}). Use passed only if all requirements are supported, needs_work for actionable gaps, waiting for an external process (include a positive delay_ms), or blocked for an unresolved dependency. Give evidence in the user's language.\n"

// Read the first accepted verdict in dispatch order after the final step
// completes. Parallel callbacks must not publish or overwrite a verdict.
func verificationResult(result *core.AgentResult) string {
	if len(result.Steps) == 0 {
		return ""
	}
	last := result.Steps[len(result.Steps)-1]
	for _, tool := range last.Content.ToolResults() {
		if tool.ToolName != "codemode" || !tool.StopTurn || tool.ProviderExecuted || tool.Result == nil || tool.Result.GetType() == model.ToolResultContentTypeError {
			continue
		}
		script := core.ScriptDetails(tool.ClientMetadata)
		if !script.Complete {
			continue
		}
		for _, call := range script.Calls {
			if call.Name == verificationToolName && call.Stop && !call.Rejected && call.Error == "" {
				return call.Metadata
			}
		}
	}
	return ""
}

func (r *Runtime) Bind(call *core.AgentStreamCall) {
	if r.Mode != "" {
		call.BeforeFinish = r.review
	} else if r.Tasks != nil && call.BeforeFinish == nil {
		call.ReviewNeeded = r.Tasks.hasSubagentWork
		call.BeforeFinish = func(ctx context.Context, _ []model.Message, _ string) (core.FinishDecision, error) {
			return r.Tasks.joinReports(ctx, r.collectReports, true)
		}
	}
}

func (r *Runtime) collectReports() string {
	if r.Tasks == nil {
		return ""
	}
	if r.Mode == "" {
		return r.Tasks.readMail(true)
	}
	mail := r.Tasks.takeMail()
	if mail != "" {
		r.State.Reports += mail + "\n"
		if page, err := core.PageOutput(r.Tasks.lifetime, r.State.Reports); err == nil {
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
	return Func(Definition{Name: "sleep", OutputSchema: TextSchema(), Description: "Collect active agents first. End the step and wait for the interval or new input.", Effects: []Effect{EffectState}}, func(ctx context.Context, in struct {
		DurationMS int64  `json:"duration_ms" minimum:"1" description:"Wait duration in milliseconds."`
		Reason     string `json:"reason" description:"Reason for waiting."`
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

func (r *Runtime) verify(ctx context.Context, brief string) (Verification, error) {
	var v Verification
	r.State.Round++
	if err := r.publish(ctx, "verifying", ""); err != nil {
		return v, err
	}
	task, err := r.Tasks.Spawn(ctx, TaskSpec{Name: fmt.Sprintf("verification_%d", r.State.Round), DisplayName: "Verifier", Role: "verifier", Message: brief, verification: true})
	if err != nil {
		return Verification{}, err
	}
	defer r.Tasks.CloseTask(context.WithoutCancel(ctx), task.ID)
	for {
		result, err := r.Tasks.Wait(ctx, task.ID, 0)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			continue
		}
		if err != nil {
			return Verification{}, err
		}
		if result.Status != "completed" {
			return Verification{}, fmt.Errorf("verification %s: %s", result.Status, result.Error)
		}
		if err := json.Unmarshal([]byte(result.Result), &v); err != nil || v.validate() != nil {
			return Verification{}, errors.New("independent verification returned no valid verdict")
		}
		return v, nil
	}
}

func (r *Runtime) review(ctx context.Context, history []model.Message, candidate string) (core.FinishDecision, error) {
	if r.Mode != core.Persistent || r.Planning {
		return r.Tasks.join(ctx, history, candidate)
	}
	decision, err := r.Tasks.joinReports(ctx, r.collectReports, false)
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
