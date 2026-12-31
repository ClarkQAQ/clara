package terminal

import (
	"cmp"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

var shellToken = regexp.MustCompile(`'[^']*'|"(?:\\.|[^"])*"|\$[a-zA-Z_][a-zA-Z0-9_]*|\$\{[^}]*\}|&&|\|\||[|;<>]|--?[a-zA-Z][a-zA-Z0-9_-]*`)

func shellSpans(command string) []tui.Span {
	var spans []tui.Span
	at := 0
	for _, match := range shellToken.FindAllStringIndex(command, -1) {
		spans = append(spans, tui.Span{Text: command[at:match[0]]})
		token := command[match[0]:match[1]]
		color := tui.Accent
		if strings.HasPrefix(token, "'") || strings.HasPrefix(token, "\"") {
			color = "\x1b[32m"
		}
		if strings.HasPrefix(token, "-") {
			color = "\x1b[33m"
		}
		spans = append(spans, tui.Span{Text: token, Style: color})
		at = match[1]
	}
	return append(spans, tui.Span{Text: command[at:]})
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
	"codemode":                   {title: scriptTitle},
	"clara__context__list":       {title: "ContextList", argument: "query"},
	"clara__context__compress":   {title: "ContextCompress"},
	"clara__context__fold":       {title: "ContextFold"},
	"clara__session__list":       {title: "SessionList", argument: "query"},
	"clara__model__list":         {title: "ModelList"},
	"clara__web__search":         {title: "WebSearch", argument: "query"},
	"clara__web__fetch":          {title: "WebFetch", argument: "url"},
	"clara__library__stat":       {title: "LibraryStat", argument: "path"},
	"clara__plan__get":           {title: "PlanGet"},
	"clara__plan__update":        {title: "PlanUpdate"},
	"clara__subagent__spawn":     {title: "SubagentSpawn", argument: "name"},
	"clara__subagent__list":      {title: "SubagentList", argument: "role"},
	"clara__subagent__send":      {title: "SubagentSend", argument: "to"},
	"clara__subagent__answer":    {title: "SubagentAnswer", argument: "name"},
	"clara__subagent__config":    {title: "SubagentConfig", argument: "name"},
	"clara__subagent__configure": {title: "SubagentConfigure", argument: "name"},
	"clara__subagent__wait":      {title: "SubagentWait", argument: "target"},
	"clara__subagent__stop":      {title: "SubagentStop", argument: "name"},
	"clara__subagent__close":     {title: "SubagentClose", argument: "target"},
}

func toolTitle(activity session.ToolActivity) string {
	if presentation, ok := toolPresentations[activity.Name]; ok {
		return presentation.title
	}
	return cmp.Or(activity.Title, activity.Name)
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
	return tui.SingleLine(value)
}

func toolDetail(activity session.ToolActivity) string {
	if presentation, ok := toolPresentations[activity.Name]; ok {
		return toolArgument(activity.Arguments, presentation.argument)
	}
	return activity.Detail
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
	a.activity.lastText = time.Time{}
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
