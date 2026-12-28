package terminal

import (
	"cmp"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	session "clara/internal/store/code"
)

var shellToken = regexp.MustCompile(`'[^']*'|"(?:\\.|[^"])*"|\$[a-zA-Z_][a-zA-Z0-9_]*|\$\{[^}]*\}|&&|\|\||[|;<>]|--?[a-zA-Z][a-zA-Z0-9_-]*`)

func shellSpans(command string) []span {
	var spans []span
	at := 0
	for _, match := range shellToken.FindAllStringIndex(command, -1) {
		spans = append(spans, span{text: command[at:match[0]]})
		token := command[match[0]:match[1]]
		color := accent
		if strings.HasPrefix(token, "'") || strings.HasPrefix(token, "\"") {
			color = "\x1b[32m"
		}
		if strings.HasPrefix(token, "-") {
			color = "\x1b[33m"
		}
		spans = append(spans, span{text: token, style: color})
		at = match[1]
	}
	return append(spans, span{text: command[at:]})
}

func indicator(now time.Time) string {
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[(now.UnixMilli()/100)%int64(len(frames))]
}

const scriptTitle = "Tools"

var toolPresentations = map[string]struct {
	title    string
	argument string
}{
	"codemode":          {title: scriptTitle},
	"stat":              {title: "Stat", argument: "path"},
	"fs_instructions":   {title: "Instructions", argument: "path"},
	"review_changes":    {title: "ReviewChanges", argument: "kind"},
	"get_plan":          {title: "Plan"},
	"update_plan":       {title: "UpdatePlan"},
	"get_goal":          {title: "Goal"},
	"update_goal":       {title: "UpdateGoal", argument: "status"},
	"spawn_agent":       {title: "SpawnAgent", argument: "task_name"},
	"subagent_task":     {title: "SubagentTask", argument: "task_name"},
	"list_agents":       {title: "ListAgents"},
	"send_message":      {title: "SendMessage", argument: "target"},
	"followup_task":     {title: "FollowupTask", argument: "target"},
	"wait_agent":        {title: "WaitAgent", argument: "target"},
	"interrupt_agent":   {title: "InterruptAgent", argument: "target"},
	"close_agent":       {title: "CloseAgent", argument: "target"},
	"list_acp_sessions": {title: "ListACPSessions", argument: "role"},
}

func toolTitle(activity session.ToolActivity) string {
	if presentation, ok := toolPresentations[activity.Name]; ok {
		return presentation.title
	}
	switch activity.Name {
	case "read_skill", "read_skill_resource":
		return "Skill"
	default:
		return cmp.Or(activity.Title, activity.Name)
	}
}

func toolArgument(arguments, key string) string {
	if key == "" {
		return ""
	}
	var args map[string]json.RawMessage
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	var value string
	if json.Unmarshal(args[key], &value) != nil {
		return ""
	}
	return singleLine(value)
}

func toolDetail(activity session.ToolActivity) string {
	if presentation, ok := toolPresentations[activity.Name]; ok {
		return toolArgument(activity.Arguments, presentation.argument)
	}
	switch activity.Name {
	case "read_skill", "read_skill_resource":
		var args struct {
			Name string `json:"name"`
			Path string `json:"path"`
		}
		if json.Unmarshal([]byte(activity.Arguments), &args) != nil {
			return ""
		}
		name := singleLine(args.Name)
		if name != "" && activity.Name == "read_skill_resource" {
			if path := singleLine(args.Path); path != "" {
				return name + "/" + path
			}
		}
		return name
	default:
		return activity.Detail
	}
}

func (a *app) onToolActivity(activity session.ToolActivity) {
	if activity.CallID == "" {
		return
	}
	if isChecklistTool(&activity) && (activity.Active() || activity.Status == "succeeded") {
		return
	}
	a.refreshOutput(activity)
	if a.conv != nil && (activity.Name == "exec_command" || activity.Name == "write_stdin") {
		for _, latest := range a.conv.Store.Commands() {
			if latest.Key() == activity.Key() {
				activity = latest
				break
			}
		}
	}
	a.flushStream()
	a.activity.quiet = false
	for i, cell := range a.view.history {
		if cell.Tool != nil && cell.Tool.Key() == activity.Key() {
			snapshot := activity
			a.view.sourceBytes += snapshot.DisplayBytes() - cell.Tool.DisplayBytes()
			a.view.history[i].Tool = &snapshot
			a.reflow = true
			return
		}
	}
	for i, tool := range a.toolGroup {
		if tool.Key() == activity.Key() {
			a.toolGroup[i] = activity
			a.flushTools()
			return
		}
	}
	a.view.rememberStep(activity.Key(), a.toolGroup)
	a.toolGroup = append(a.toolGroup, activity)
	a.flushTools()
}

func (a *app) flushTools() {
	for _, tool := range a.toolGroup {
		if tool.Active() {
			return
		}
	}
	a.commitSteps(toolCells(a.toolGroup))
	a.view.liveTools = nil
	a.toolGroup = nil
}

func (a *app) finishTools(cancelled bool) {
	for i, tool := range a.toolGroup {
		if tool.Active() {
			tool.Status = "failed"
			tool.Error = "Execution ended before a result was received"
			if cancelled {
				tool.Status = "cancelled"
				tool.Error = "Interrupted"
			}
			tool.Finished = time.Now()
			a.toolGroup[i] = tool
		}
	}
	a.flushTools()
}

func (p *painter) indicator(now time.Time) string {
	if p.animate != nil && !*p.animate {
		return "•"
	}
	return indicator(now)
}
