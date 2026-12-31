package terminal

import (
	"strings"

	"clara/pkg/tui"
)

type commandKind uint8

const (
	simpleCommand commandKind = iota
	submenu
	actionGroup
	optionalArgs
	requiredArgs
)

type commandSpec struct {
	name, description string
	kind              commandKind
	busy              bool
}

func (spec commandSpec) group() bool {
	return spec.kind == submenu || spec.kind == actionGroup
}

var commands = []commandSpec{
	{name: "/model", description: "choose a model and reasoning", kind: actionGroup},
	{name: "/model set", description: "select [--provider ID] MODEL [EFFORT]", kind: requiredArgs},
	{name: "/model swarm", description: "toggle Swarm reasoning with parallel agents"},
	{name: "/model persistent", description: "toggle Persistent reasoning with independent checks and fixes"},

	{name: "/model list", description: "list models [--provider ID] [--project]", kind: optionalArgs},
	{name: "/model show", description: "show model details [ALIAS]", kind: optionalArgs},
	{name: "/model add", description: "add models [--provider ID] [ALIAS...]", kind: optionalArgs},
	{name: "/model edit", description: "edit model mapping and parameters [ALIAS]", kind: optionalArgs},
	{name: "/model remove", description: "remove a model [ALIAS]", kind: optionalArgs},
	{name: "/model fetch", description: "fetch and select models [--provider ID]", kind: optionalArgs},

	{name: "/status", description: "show session configuration and token usage", busy: true},
	{name: "/config", description: "edit global and project settings"},
	{name: "/provider", description: "manage model providers", kind: actionGroup},
	{name: "/provider list", description: "list providers [--project]", kind: optionalArgs},
	{name: "/provider show", description: "show provider details [ID]", kind: optionalArgs},
	{name: "/provider add", description: "add a provider [ID]", kind: optionalArgs},
	{name: "/provider edit", description: "edit a provider [ID]", kind: optionalArgs},
	{name: "/provider remove", description: "remove a provider and its models [ID]", kind: optionalArgs},

	{name: "/new", description: "start a new chat"},
	{name: "/resume", description: "resume a saved chat [ID]", kind: optionalArgs},
	{name: "/fork", description: "fork the current chat"},
	{name: "/search", description: "search saved conversations [TEXT] or show the next page", kind: optionalArgs, busy: true},
	{name: "/clear", description: "clear the terminal and start a new chat"},

	{name: "/plan", description: "switch to Plan mode", kind: actionGroup},
	{name: "/plan checklist", description: "browse execution checklist updates", busy: true},
	{name: "/plan propose", description: "turn the latest Plan mode reply into a proposal"},
	{name: "/plan pause", description: "pause the active plan", busy: true},
	{name: "/plan continue", description: "resume an approved plan"},
	{name: "/plan discard", description: "discard the proposal or stop its execution", busy: true},
	{name: "/plan off", description: "turn off Plan mode", busy: true},

	{name: "/run", description: "inspect or control agent work", kind: submenu},
	{name: "/run steps", description: "expand or collapse an execution section", busy: true},
	{name: "/run output", description: "inspect or copy command and script output", busy: true},
	{name: "/run answer", description: "answer pending questions", busy: true},
	{name: "/run continue", description: "resume approved work or an unfinished Persistent task"},
	{name: "/run cancel", description: "interrupt the active turn", busy: true},

	{name: "/queue", description: "list pending messages", kind: actionGroup, busy: true},
	{name: "/queue follow", description: "queue a follow-up instruction TEXT", kind: requiredArgs, busy: true},
	{name: "/queue edit", description: "return message NUMBER to the editor", kind: requiredArgs, busy: true},

	{name: "/context", description: "inspect the model context"},
	{name: "/compact", description: "summarize the conversation to free context"},
	{name: "/fold", description: "keep the latest exchange in context"},

	{name: "/pwd", description: "show the current working directory", busy: true},

	{name: "/terminal", description: "list terminal windows", kind: actionGroup, busy: true},
	{name: "/terminal list", description: "list terminal windows", busy: true},
	{name: "/terminal open", description: "open and attach to a new shell", busy: true},
	{name: "/terminal attach", description: "attach to WINDOW", kind: requiredArgs, busy: true},
	{name: "/terminal rename", description: "rename WINDOW [NAME...]", kind: requiredArgs, busy: true},
	{name: "/terminal capture", description: "show the screen of WINDOW", kind: requiredArgs, busy: true},
	{name: "/terminal restart", description: "restart an ended WINDOW", kind: requiredArgs, busy: true},
	{name: "/terminal close", description: "close WINDOW", kind: requiredArgs, busy: true},
	{name: "/terminal close-all", description: "stop all running terminals", busy: true},

	{name: "/cloud", description: "manage Clara Cloud access", kind: submenu},
	{name: "/cloud login", description: "sign in to Clara Cloud [INSTANCE]", kind: optionalArgs},
	{name: "/cloud logout", description: "sign out and disconnect this device"},

	{name: "/skills", description: "list, enable or disable skills"},
	{name: "/mcp", description: "list MCP servers and connection status", busy: true},

	{name: "/attach", description: "attach a local image PATH", kind: requiredArgs, busy: true},
	{name: "/help", description: "show commands and keyboard shortcuts", busy: true},
	{name: "/exit", description: "exit Clara Code", busy: true},
}

type commandMenu struct {
	text     string
	selected int
	hidden   bool
}

func findCommand(name string) (commandSpec, bool) {
	for _, spec := range commands {
		if spec.name == name {
			return spec, true
		}
	}
	return commandSpec{}, false
}

// Resolve only the command path. Arguments keep their original case, spaces and line breaks.
func parseCommand(line string) (commandSpec, string, bool) {
	first, rest, multiline := strings.Cut(line, "\n")
	name, arg := splitCommand(first)
	spec, known := findCommand(strings.ToLower(name))
	for known && spec.group() && arg != "" {
		child, tail := splitCommand(arg)
		name += " " + child
		spec, known = findCommand(strings.ToLower(name))
		arg = tail
	}
	if !known {
		return commandSpec{name: name}, "", false
	}
	if multiline {
		arg = strings.TrimSpace(arg + "\n" + rest)
	}
	return spec, arg, true
}

func (a *app) menuMatches() []commandSpec {
	menu := &a.commandMenu
	if menu.text != a.editor.text {
		menu.text = a.editor.text
		menu.selected = 0
		menu.hidden = false
	}
	if menu.hidden || !strings.HasPrefix(menu.text, "/") || strings.ContainsAny(menu.text, "\r\n") {
		return nil
	}
	var exact, prefix []commandSpec
	filter := strings.ToLower(strings.Join(strings.Fields(menu.text), " "))
	if strings.HasSuffix(menu.text, " ") || strings.HasSuffix(menu.text, "\t") {
		filter += " "
	}
	for _, spec := range commands {
		if spec.name == filter {
			exact = append(exact, spec)
		} else if rest, ok := strings.CutPrefix(spec.name, filter); ok && !strings.Contains(rest, " ") {
			prefix = append(prefix, spec)
		}
	}
	matches := append(exact, prefix...)
	menu.selected = min(menu.selected, max(0, len(matches)-1))
	return matches
}

func (a *app) commandBlockedBy(spec commandSpec) string {
	if a.compaction != nil {
		switch spec.name {
		case "/skills":
			return ""
		case "/search", "/run answer", "/plan pause", "/plan discard", "/plan off":
			return "context compaction"
		}
		if !spec.busy {
			return "context compaction"
		}
	} else if a.run != nil && !spec.busy {
		return "the current turn"
	}
	return ""
}

func (a *app) commandRows(available int) []string {
	matches := a.menuMatches()
	if len(matches) == 0 || available <= 0 {
		return nil
	}
	p := &a.view
	limit := min(8, available)
	start := min(max(0, a.commandMenu.selected-limit+1), max(0, len(matches)-limit))
	nameWidth := 0
	for _, spec := range matches {
		nameWidth = max(nameWidth, tui.Width(spec.menuLabel()))
	}
	nameWidth = min(nameWidth, p.Width-12)
	var lines []string
	for i := start; i < min(len(matches), start+limit); i++ {
		spec := matches[i]
		description := spec.description
		if blocked := a.commandBlockedBy(spec); blocked != "" && spec.kind != submenu {
			description += " (after " + strings.TrimPrefix(blocked, "the ") + ")"
		}
		style := tui.Dim
		if i == a.commandMenu.selected {
			style = tui.Accent + tui.Bold
		}
		if p.Width < 32 {
			lines = append(lines, p.Style(style, tui.Truncate("  "+spec.menuLabel(), p.Width)))
			continue
		}
		left := "  " + tui.Truncate(spec.menuLabel(), nameWidth)
		left += strings.Repeat(" ", max(1, nameWidth+4-tui.Width(left)))
		lines = append(lines, p.Style(style, left+tui.Truncate(description, max(1, p.Width-tui.Width(left)))))
	}
	return lines
}

func (spec commandSpec) menuLabel() string {
	if spec.group() {
		return spec.name + " ›"
	}
	return spec.name
}

func (a *app) needsCompletion(spec commandSpec) bool {
	if spec.name == "/queue follow" && len(a.attachments) > 0 {
		return false
	}
	return spec.kind == submenu || spec.kind == requiredArgs
}

func (a *app) completeCommand(spec commandSpec) {
	text := spec.name
	if spec.kind != simpleCommand {
		text += " "
	}
	a.editor.replace(text)
	a.historyAt = -1
	a.hint = ""
	a.commandMenu = commandMenu{text: text, hidden: !spec.group()}
}

func (a *app) handleCommandMenu(input tui.Key) (handled, exit bool) {
	matches := a.menuMatches()
	if len(matches) == 0 {
		return false, false
	}
	menu := &a.commandMenu
	switch input.Code {
	case "escape":
		menu.hidden = true
	case "up":
		menu.selected = (menu.selected + len(matches) - 1) % len(matches)
	case "down":
		menu.selected = (menu.selected + 1) % len(matches)
	case "tab":
		a.completeCommand(matches[menu.selected])
	case "enter":
		spec := matches[menu.selected]
		if a.needsCompletion(spec) {
			a.completeCommand(spec)
			return true, false
		}
		if blocked := a.commandBlockedBy(spec); blocked != "" {
			a.recordInput(spec.name)
			a.hint = "Finish or interrupt " + blocked + " to use " + spec.name
			return true, false
		}
		a.editor.replace("")
		a.historyAt = -1
		a.hint = ""
		*menu = commandMenu{}
		return true, a.submit(spec.name)
	default:
		return false, false
	}
	return true, false
}
