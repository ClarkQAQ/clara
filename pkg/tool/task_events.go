package tool

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
)

type TaskEvent struct {
	// ScriptID below belongs to subagent receipts, separate from a child tool's script.
	ToolScriptID    string          `json:"tool_script_id,omitempty"`
	ParentCallID    string          `json:"parent_call_id,omitempty"`
	Offset          int64           `json:"offset,omitempty"`
	ShellOutput     *ShellDetails   `json:"shell_output,omitempty"`
	ScriptID        string          `json:"script_id,omitempty"`
	Outcome         json.RawMessage `json:"outcome,omitempty"`
	At              int64           `json:"at,omitempty"`
	Round           int64           `json:"round,omitempty"`
	Step            int             `json:"step,omitempty"`
	Model           string          `json:"model,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	RuntimeMode     string          `json:"runtime_mode,omitempty"`
	CallID          string          `json:"call_id,omitempty"`
	Truncated       bool            `json:"truncated,omitempty"`
	Queued          bool            `json:"queued,omitempty"`
	Change          *TaskChange     `json:"change,omitempty"`
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Path            string          `json:"path"`
	From            string          `json:"from"`
	Role            string          `json:"role"`
	Kind            string          `json:"kind"`
	Text            string          `json:"text,omitempty"`
	Tool            string          `json:"tool,omitempty"`
}

// UnmarshalJSON also reads command results stored before the Shell rename.
func (e *TaskEvent) UnmarshalJSON(data []byte) error {
	type event TaskEvent
	var saved struct {
		event
		Legacy *ShellDetails `json:"bash_output"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	*e = TaskEvent(saved.event)
	if e.ShellOutput == nil {
		e.ShellOutput = saved.Legacy
	}
	return nil
}

func excerpt(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return strings.ToValidUTF8(text[:n], "") + "…"
}

func (s *TaskScope) consumeLocked(id string) {
	s.mail = slices.DeleteFunc(s.mail, func(i TaskInfo) bool { return i.ID == id && i.Status != "message" })
}

func (s *TaskScope) notifyLocked(info TaskInfo) {
	s.mail = append(s.mail, info)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *TaskScope) runningLocked() bool {
	for _, entry := range s.manager.tasks {
		if entry.parent == s.id && (entry.info.Status == "running" || entry.info.Status == "starting") {
			return true
		}
	}
	return false
}

func (s *TaskScope) hasSubagentWork() bool {
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	for _, entry := range s.manager.tasks {
		if entry.parent == s.id && entry.info.Tools != nil && (entry.info.Status == "running" || entry.info.Status == "starting") {
			return true
		}
	}
	return slices.ContainsFunc(s.mail, func(i TaskInfo) bool { return i.Tools != nil })
}

func (s *TaskScope) takeMail() string {
	return s.readMail(false)
}

func (s *TaskScope) readMail(scriptOnly bool) string {
	s.manager.mu.Lock()
	mail := s.mail
	s.mail = nil
	if scriptOnly {
		var reports []TaskInfo
		for _, info := range mail {
			if info.Tools != nil {
				reports = append(reports, info)
			} else {
				s.mail = append(s.mail, info)
			}
		}
		mail = reports
	}
	s.manager.mu.Unlock()
	if len(mail) == 0 {
		return ""
	}
	raw, _ := json.Marshal(mail)
	if len(mail) == 1 && mail[0].paged {
		return string(raw)
	}
	if page, err := core.PageOutput(s.lifetime, string(raw)); err == nil {
		return page
	}
	// Keep the original available for the host if the output store failed.
	return string(raw)
}

func (s *TaskScope) join(ctx context.Context, _ []model.Message, _ string) (core.FinishDecision, error) {
	return s.joinReports(ctx, s.takeMail, false)
}

func (s *TaskScope) joinReports(ctx context.Context, collect func() string, scriptOnly bool) (core.FinishDecision, error) {
	notify := s.options.OnJoin
	for {
		var idle bool
		if scriptOnly {
			idle = !s.hasSubagentWork()
		} else {
			s.manager.mu.Lock()
			idle = !s.runningLocked()
			s.manager.mu.Unlock()
		}
		if mail := collect(); mail != "" {
			return core.FinishDecision{Feedback: "Reconcile these agent reports and verify the integrated work before finishing:\n" + mail}, nil
		}
		if idle {
			return core.FinishDecision{}, nil
		}
		if notify != nil {
			notify(true)
			defer notify(false)
			notify = nil
		}
		select {
		case <-ctx.Done():
			return core.FinishDecision{}, ctx.Err()
		case <-s.wake:
		}
	}
}

func (s *TaskScope) CancelRunning() {
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	for _, entry := range s.manager.tasks {
		if entry.run != nil && strings.HasPrefix(entry.info.Path, s.path+"/") {
			entry.run.Cancel()
		}
	}
}
