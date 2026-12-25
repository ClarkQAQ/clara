package tool

import (
	"encoding/json"
	"errors"
	"strings"

	"clara/pkg/model"
)

// TaskObservation is a receipt for an observed tool outcome, not a semantic verdict.
type TaskObservation struct {
	CallID  string `json:"call_id"`
	Tool    string `json:"tool"`
	Path    string `json:"path,omitempty"`
	Outcome string `json:"outcome"`
}

// ObservedChecks only considers paired calls and results. Command output may
// contain arbitrary status-like text, so inspect the host's leading status only.
func ObservedChecks(messages []model.Message) []TaskObservation {
	var observations []TaskObservation
	calls := make(map[string]model.ToolCallPart)
	for _, msg := range messages {
		for _, part := range msg.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok {
				if msg.Role == model.MessageRoleAssistant && !call.ProviderExecuted && (call.ToolName == "read" || call.ToolName == "exec_command" || call.ToolName == "write_stdin") {
					calls[call.ToolCallID] = call
				}
				continue
			}
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok || msg.Role != model.MessageRoleTool || result.ProviderExecuted {
				continue
			}
			call, ok := calls[result.ToolCallID]
			if !ok || call.ToolCallID == "" {
				continue
			}
			delete(calls, result.ToolCallID)
			obs := TaskObservation{CallID: call.ToolCallID, Tool: call.ToolName, Outcome: "unverified"}
			if call.ToolName == "read" {
				var args struct {
					Path string `json:"path"`
				}
				if json.Unmarshal([]byte(call.Input), &args) == nil {
					obs.Path = args.Path
				}
			}
			if _, failed := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Output); failed {
				obs.Outcome = "failed"
			} else if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output); ok {
				header := text.Text
				if strings.HasPrefix(header, "session_id: ") {
					_, header, _ = strings.Cut(header, "\n")
				}
				switch {
				case call.ToolName == "read", strings.HasPrefix(header, "Exit 0\n"), strings.HasPrefix(header, "running: false\nexit_code: 0\n"):
					obs.Outcome = "passed"
				case strings.HasPrefix(header, "Exit "), strings.HasPrefix(header, "running: false\nexit_code: "):
					obs.Outcome = "failed"
				}
			}
			observations = append(observations, obs)
		}
	}
	return observations
}

func (c TaskCheck) verify(observed []TaskObservation) error {
	switch c.Kind {
	case "", "content":
		if c.CallID == "" {
			return nil
		}
	case "file", "format", "test":
		if c.Outcome != "passed" && c.CallID == "" {
			return nil
		}
	default:
		return errors.New("unknown check kind")
	}
	found := false
	for _, obs := range observed {
		if obs.CallID != c.CallID {
			continue
		}
		if c.Outcome == "passed" && (obs.Outcome != "passed" || (c.Kind == "test" && obs.Tool == "read")) {
			return errors.New("the cited tool result does not establish a successful check")
		}
		if found {
			return errors.New("the cited call_id is ambiguous; verify using a distinct tool call")
		}
		found = true
	}
	if found {
		return nil
	}
	return errors.New("cite the observed check's call_id or mark the criterion unverified")
}
