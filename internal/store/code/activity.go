package code

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/shell"
)

type ToolActivity struct {
	Group             string    `json:"group,omitempty"`
	ParentToolCallID  string    `json:"parent_tool_call_id,omitempty"`
	ScriptID          string    `json:"script_id,omitempty"`
	CallCount         int       `json:"call_count,omitempty"`
	ArgumentsRef      string    `json:"arguments_ref,omitempty"`
	ErrorRef          string    `json:"error_ref,omitempty"`
	ResultBytes       int64     `json:"result_bytes,omitempty"`
	DetailSaveError   string    `json:"detail_save_error,omitempty"`
	OutputRef         string    `json:"output_ref,omitempty"`
	OutputBytes       int64     `json:"output_bytes,omitempty"`
	OutputKnown       bool      `json:"output_known,omitempty"`
	OutputIncomplete  bool      `json:"output_incomplete,omitempty"`
	OutputSaveError   string    `json:"output_save_error,omitempty"`
	OutputStreamError string    `json:"output_stream_error,omitempty"`
	Owner             string    `json:"owner,omitempty"`
	Interaction       string    `json:"interaction,omitempty"`
	Input             string    `json:"input,omitempty"`
	CommandRevision   uint64    `json:"command_revision,omitempty"`
	ID                string    `json:"id,omitempty"`
	CallID            string    `json:"call_id"`
	Name              string    `json:"name"`
	Arguments         string    `json:"arguments,omitempty"`
	Title             string    `json:"title"`
	Detail            string    `json:"detail,omitempty"`
	Status            string    `json:"status"`
	Started           time.Time `json:"started"`
	Finished          time.Time `json:"finished,omitempty"`
	SessionID         string    `json:"session_id,omitempty"`
	ExitCode          *int      `json:"exit_code,omitempty"`
	DurationMS        int64     `json:"duration_ms,omitempty"`
	Output            string    `json:"output,omitempty"`
	Omitted           int       `json:"omitted,omitempty"`
	Error             string    `json:"error,omitempty"`
}

type CommandOutcome struct {
	Snapshot   bool   `json:"snapshot,omitempty"`
	Revision   uint64 `json:"revision,omitempty"`
	Output     string `json:"output,omitempty"`
	Running    bool   `json:"running"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Stopped    bool   `json:"stopped,omitempty"`
	Omitted    int    `json:"omitted,omitempty"`
}

type RetryStatus struct {
	Attempt int    `json:"attempt"`
	Limit   int    `json:"limit"`
	DelayMS int64  `json:"delay_ms"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func NewToolActivity(call model.ToolCallContent, now time.Time) ToolActivity {
	activity := ToolActivity{Group: core.ToolGroup(call.ToolName), CallID: call.ToolCallID, ParentToolCallID: call.ParentToolCallID, ScriptID: call.ScriptID, Name: call.ToolName, Arguments: excerpt(call.Input, 16<<10), Status: "running", Started: now}
	var args struct {
		Command, Path, Query, Pattern, Input, Name, From, To, Ref string
	}
	_ = json.Unmarshal([]byte(call.Input), &args)
	switch call.ToolName {
	case "exec_command", "shell", "bash":
		activity.Title, activity.Detail = "Shell", args.Command
	case "codemode":
		activity.Title = "Code Mode"
	case "clara__terminal__open", "clara__terminal__read", "clara__terminal__send", "clara__terminal__capture", "clara__terminal__close", "clara__terminal__list":
		var terminal struct{ Window any }
		_ = json.Unmarshal([]byte(call.Input), &terminal)
		activity.Title = "Terminal " + strings.TrimPrefix(call.ToolName, "clara__terminal__")
		if terminal.Window != nil {
			activity.Detail = fmt.Sprint(terminal.Window)
		} else {
			activity.Detail = args.Name
		}
	case "write_stdin":
		activity.Title = "Background terminal"
	case "read", "document_read":
		activity.Title, activity.Detail = "Read", args.Path
		if activity.Detail == "" && call.ToolName == "read" {
			activity.Detail = args.Ref
		}
	case "list", "glob", "grep":
		activity.Title = "Search"
		activity.Detail = strings.TrimSpace(strings.Join([]string{args.Query, args.Pattern, args.Path}, " "))
	case "edit":
		activity.Title, activity.Detail = "Edit", args.Path
		if activity.Detail == "" {
			activity.Detail, _, _ = strings.Cut(args.Input, "\n")
		}
	case "move", "copy":
		activity.Title = strings.ToUpper(call.ToolName[:1]) + call.ToolName[1:]
		activity.Detail = strings.TrimSpace(args.From + " → " + args.To)
	case "view", "write", "mkdir", "remove":
		activity.Title = strings.ToUpper(call.ToolName[:1]) + call.ToolName[1:]
		activity.Detail = args.Path
	default:
		activity.Title = call.ToolName
		if strings.HasPrefix(call.ToolName, "mcp__") {
			activity.Title = "MCP"
			activity.Detail = strings.TrimPrefix(call.ToolName, "mcp__")
			if strings.TrimSpace(call.Input) != "" && strings.TrimSpace(call.Input) != "{}" {
				activity.Detail += " " + excerpt(call.Input, 240)
			}
		} else {
			activity.Detail = strings.TrimSpace(strings.Join([]string{args.Name, args.Path}, " "))
		}
	}
	activity.Detail = excerpt(strings.Join(strings.Fields(activity.Detail), " "), 8000)
	return activity
}

func (t ToolActivity) Key() string {
	if t.ID != "" {
		return t.ID
	}
	return t.CallID
}

func (t ToolActivity) DisplayBytes() int {
	return len(t.Arguments) + len(t.Detail) + len(t.Output) + len(t.Error) + len(t.Input)
}

func (t ToolActivity) Active() bool {
	return t.Status == "running"
}

// Shell reports a current or recorded one-shot command, including legacy history.
func (t ToolActivity) Shell() bool {
	return t.Name == "shell" || t.Name == "bash"
}

func (t ToolActivity) Background() bool {
	return t.Status == "background"
}

func PreviewOutput(text string, limit int) (string, int) {
	text = strings.TrimRight(text, "\r\n")
	if text == "" {
		return "", 0
	}
	if len(text) <= limit {
		return text, 0
	}
	headBudget := limit / 2
	tailBudget := limit - headBudget
	head := excerpt(text, headBudget)
	if cut := strings.LastIndexByte(head, '\n'); cut >= 0 {
		head = head[:cut]
	}
	tailStart := max(len(head), len(text)-tailBudget)
	for tailStart < len(text) && text[tailStart]&0xc0 == 0x80 {
		tailStart++
	}
	tail := text[tailStart:]
	if cut := strings.IndexByte(tail, '\n'); cut >= 0 {
		tail = tail[cut+1:]
	}
	omitted := max(1, strings.Count(text, "\n")-strings.Count(head, "\n")-strings.Count(tail, "\n")-1)
	return head + "\n…\n" + tail, omitted
}

func (t ToolActivity) WithResult(result model.ToolResultContent, now time.Time) ToolActivity {
	t.Status = "succeeded"
	t.Error = ""
	t.Finished = now
	t.DurationMS = max(0, now.Sub(t.Started).Milliseconds())
	var output string
	if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Result); ok {
		output = text.Text
	} else if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Result); ok {
		output = media.Text
	}
	if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Result); ok {
		t.Status = "failed"
		if failure.Error != nil {
			t.Error = excerpt(failure.Error.Error(), 1000)
		}
	}
	if detail := shell.OutputDetails(result.ClientMetadata); detail != nil {
		t.OutputRef, t.OutputBytes, t.OutputKnown = detail.Ref, detail.Bytes, true
		t.OutputIncomplete, t.OutputSaveError = detail.Incomplete, detail.SaveError
		t.OutputStreamError = detail.StreamError
		t.ExitCode = &detail.ExitCode
		if t.Output == "" || detail.StreamError != "" {
			text := output
			if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Result); ok && failure.Error != nil {
				text = failure.Error.Error()
			}
			_, body, _ := strings.Cut(text, "\n")
			t.Output = CommandPreview(body)
		}
		switch {
		case detail.TimedOut:
			t.Status, t.Error = "failed", "Command timed out"
		case detail.Cancelled:
			t.Status, t.Error = "cancelled", "Command stopped"
		case detail.Incomplete:
			t.Status = "failed"
		case detail.ExitCode != 0:
			t.Status, t.Error = "failed", fmt.Sprintf("exit %d", detail.ExitCode)
		}
		return t
	}
	var metadata struct {
		Command *CommandOutcome `json:"clara_command"`
	}
	if json.Unmarshal([]byte(result.ClientMetadata), &metadata) == nil && metadata.Command != nil {
		command := metadata.Command
		t.ExitCode = command.ExitCode
		t.DurationMS = max(t.DurationMS, command.DurationMS)
		t.SessionID = command.SessionID
		if command.Running {
			t.Status = "background"
			t.Finished = time.Time{}
		}
		if command.ExitCode != nil && *command.ExitCode != 0 {
			t.Status = "failed"
			t.Error = fmt.Sprintf("exit %d", *command.ExitCode)
		}
		if command.TimedOut {
			t.Status = "failed"
			t.Error = "Command timed out"
		}
		if command.Stopped {
			t.Status = "cancelled"
			t.Error = "Command stopped"
		}
		addition, omitted := PreviewOutput(command.Output, 16<<10)
		if t.Output != "" && !command.Snapshot {
			if addition == "" {
				addition = t.Output
			} else {
				addition = t.Output + "\n" + addition
			}
		}
		oldOmitted := t.Omitted
		t.Output, t.Omitted = PreviewOutput(addition, 16<<10)
		t.Omitted += oldOmitted + command.Omitted + omitted
		if command.Snapshot {
			t.Output, t.Omitted = PreviewOutput(command.Output, 16<<10)
			t.Omitted += command.Omitted
			t.CommandRevision = command.Revision
		}
		return t
	}
	t.Output, t.Omitted = PreviewOutput(output, 16<<10)
	return t
}

func (t ToolActivity) Bounded(limit int) ToolActivity {
	if t.DisplayBytes() <= limit {
		return t
	}
	t.Arguments = excerpt(t.Arguments, max(0, limit/4))
	t.Input = excerpt(t.Input, max(0, limit/8))
	t.Detail = excerpt(t.Detail, min(1000, max(0, limit/8)))
	t.Error = excerpt(t.Error, min(1000, max(0, limit/8)))
	outputLimit := max(0, limit-len(t.Arguments)-len(t.Detail)-len(t.Error)-len(t.Input))
	if outputLimit > 100 {
		var omitted int
		t.Output, omitted = PreviewOutput(t.Output, outputLimit)
		t.Omitted += omitted
	} else {
		t.Output = ""
		t.Omitted++
	}
	return t
}
