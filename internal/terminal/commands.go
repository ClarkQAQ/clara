package terminal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"clara/pkg/core/prompt"

	"clara/internal/coding"
	session "clara/internal/store/code"
	"clara/pkg/util/localtime"
)

func (a *app) handle(input key) bool {
	input = a.bindKey(input)
	if a.op == nil && a.picker == nil && a.question == nil {
		if input.code == "ctrl-v" {
			a.loadAttachments(nil, true)
			return false
		}
		if input.code == "ctrl-g" {
			a.manageAttachments()
			return false
		}
		if input.code == "paste" {
			if paths, recognized, err := coding.ImagePaths(input.text, a.space.Cwd); recognized {
				if a.attachmentResults != nil {
					a.editor.insert(input.text)
					return false
				}
				if err != nil {
					a.notice(err)
					a.editor.insert(input.text)
				} else if !a.loadAttachments(paths, false, input.text) {
					a.editor.insert(input.text)
				}
				return false
			}
		}
	}

	if a.op != nil {
		if input.code == "escape" || input.code == "ctrl-c" {
			a.stopOp()
		} else {
			a.operationDraft.key(input)
		}
		return false
	}
	if a.question != nil {
		form := a.question
		if (input.code == "escape" && !form.editingNotes()) || input.code == "ctrl-c" {
			form.hidden = true
			a.question = nil
			a.syncQuestions(false, false)
		} else if form.key(input) {
			a.question = nil
			if form.pending.ID != "" {
				a.submitQuestions(form)
			}
		}
		return false
	}
	if a.picker != nil {
		return a.handlePicker(input)
	}
	if input.code == "ctrl-r" {
		a.openHistorySearch()
		return false
	}
	if a.historyAt >= 0 && (input.code == "up" || input.code == "down") {
		a.recall(input.code)
		return false
	}
	if a.handleSkillMenu(input) {
		return false
	}
	if handled, exit := a.handleCommandMenu(input); handled {
		return exit
	}
	if input.code != "escape" && a.primed {
		a.primed, a.hint = false, ""
	}
	switch input.code {
	case "ctrl-c":
		if a.run != nil {
			a.interrupt()
			return false
		}
		if a.editor.text != "" || len(a.attachments) > 0 {
			a.editor.replace("")
			a.attachments = nil
			a.historyAt = -1
			return false
		}
		return true
	case "ctrl-d":
		if a.editor.text == "" && len(a.attachments) == 0 && a.run == nil {
			return true
		}
	case "escape":
		switch {
		case a.run != nil:
			a.interrupt()
		case a.editor.text == "" && len(a.attachments) == 0 && len(a.prompts) > 0:
			if a.primed {
				a.openRewind()
				a.primed, a.hint = false, ""
			} else {
				a.primed = true
				a.hint = "Press Esc again to edit a previous message"
			}
		}
		return false
	case "backtab":
		if a.run == nil || (a.runHasPlan && a.mode == prompt.Plan) {
			a.setPlanMode(a.mode != prompt.Plan)
		}
		return false
	case "enter":
		if a.attachmentResults != nil && slices.ContainsFunc(a.editor.images, func(span imageSpan) bool { return span.pending }) {
			a.hint = "Wait for the image to finish loading"
			return false
		}
		a.syncDraftImages()
		line := strings.TrimSpace(a.editor.text)
		if limit := a.host.Config.TUI.InputBytes; limit > 0 && len(line) > limit {
			a.hint = fmt.Sprintf("Input is %d bytes. Shorten it or raise tui.input_bytes (%d).", len(line), limit)
			return false
		}
		if line == "" && len(a.attachments) == 0 {
			return false
		}
		a.editor.replace("")
		a.historyAt = -1
		a.hint = ""
		return a.submit(line)
	case "up", "down":
		width := max(1, a.view.width-2)
		if len(a.editor.images) > 0 || strings.Contains(a.editor.text, "\n") || len(wrap(a.editor.text, width)) > 1 {
			direction := 1
			if input.code == "up" {
				direction = -1
			}
			a.editor.vertical(direction, width)
			return false
		}
		a.recall(input.code)
		return false
	case "ctrl-o":
		a.toggleOutputs()
		return false
	case "ctrl-l":
		return false
	}
	before := a.editor.text
	a.editor.key(input)
	if a.editor.text != before {
		a.historyAt = -1
	}
	a.syncDraftImages()
	return false
}

func (a *app) submit(line string) bool {
	a.recordInput(line)
	command, arg := splitCommand(line)
	if command == "/exit" || command == "/quit" {
		return true
	}
	if command == "/cancel" {
		a.interrupt()
		return false
	}
	if a.conv == nil {
		return false
	}
	if command == "/help" {
		var lines []string
		for _, spec := range commands {
			if spec.name != "/quit" {
				lines = append(lines, fmt.Sprintf("%-12s %s", spec.name, spec.description))
			}
		}
		keys := a.host.Config.TUI
		lines = append(lines, keys.Hint("composer", "toggle_steps")+" expands or collapses reasoning, scripts and tool output throughout the conversation.")
		lines = append(lines, a.hints("Shift+Tab switches Agent/Plan. Esc interrupts. Esc Esc previews previous prompts. Alt+Enter adds a line."),
			keys.Hint("composer", "paste_image")+" pastes an image; "+keys.Hint("composer", "attachments")+" manages attachments.")
		if search := keys.Hint("composer", "history_search"); search != "" {
			lines = append(lines, search+" searches input history.")
		}
		a.view.message("notice", strings.Join(lines, "\n"))
		return false
	}
	if command == "/pause" {
		a.pausePlan()
		return false
	}
	if command == "/queue" || command == "/withdraw" || command == "/edit-queued" {
		a.queueCommand(command, arg)
		return false
	}
	if command == "/follow" {
		if arg == "" && len(a.attachments) == 0 {
			a.notice(errors.New("usage: /follow TEXT or attach an image"))
		} else if a.run != nil {
			a.steer(arg, true)
		} else {
			a.start(arg, false)
		}
		return false
	}
	if !strings.HasPrefix(command, "/") || strings.Contains(command[1:], "/") {
		if a.run != nil {
			a.steer(line, false)
		} else {
			a.start(line, false)
		}
		return false
	}
	spec, known := findCommand(command)
	if !known {
		a.notice(errors.New("unknown command " + command + " · type /help"))
		a.editor.replace(line)
		return false
	}
	if a.run != nil && !spec.busy {
		a.notice(errors.New("finish or cancel the current turn before using " + command))
		a.editor.replace(line)
		return false
	}
	switch command {
	case "/attach":
		a.editor.replace(line)
		if arg == "" {
			a.notice(errors.New("usage: /attach PATH"))
		} else if paths, ok, err := coding.ImagePaths(arg, a.space.Cwd); err != nil {
			a.notice(err)
		} else if ok {
			a.editor.replace("")
			if !a.loadAttachments(paths, false, line) {
				a.editor.replace(line)
			}
		} else {
			a.editor.replace("")
			if !a.loadAttachments([]string{arg}, false, line) {
				a.editor.replace(line)
			}
		}
	case "/answer":
		a.syncQuestions(true, false)
		if a.question == nil {
			a.view.message("notice", "No pending questions.")
		}
	case "/plan":
		a.setPlanMode(true)
	case "/propose-plan":
		a.proposePlan()
	case "/steps":
		a.chooseSteps()
	case "/output":
		a.chooseOutput()
	case "/checklist":
		a.openChecklist()
	case "/agent":
		a.setPlanMode(false)
	case "/review":
		a.start(line, true)
	case "/swarm", "/persistent":
		mode := strings.TrimPrefix(command, "/")
		if a.conv.Store.Meta().RuntimeMode == mode {
			mode = ""
		}
		if err := a.conv.Store.SetRuntimeMode(mode); err != nil {
			a.notice(err)
		}
	case "/model":
		a.chooseModel(arg)
	case "/login", "/logout":
		a.cloudCommand(command, arg)
	case "/search":
		a.searchConversations(arg)
	case "/context":
		a.inspectContext()
	case "/fold":
		a.operation("Folding context", func(ctx context.Context) operationResult {
			err := a.conv.Fold(ctx)
			return operationResult{label: "Context folded", err: err}
		})
	case "/compact":
		mode := a.mode
		count := a.conv.Store.CompactionCount()
		a.operation("Compacting context", func(ctx context.Context) operationResult {
			err := a.conv.Compact(ctx, mode)
			return operationResult{err: err, compacted: a.conv.Store.CompactionCount() != count}
		})
	case "/new":
		a.switchSession("", false, -1, "", "New conversation")
	case "/clear":
		a.switchSession("", false, -1, "", "Cleared conversation")
	case "/status":
		a.showStatus()
	case "/terminal":
		a.terminalCommand(arg)
	case "/ps":
		a.terminalCommand("list")
	case "/stop":
		if arg != "" {
			a.terminalCommand("close " + arg)
		} else if a.windowUpdates == nil {
			a.requestWindow(windowAction{Op: "stop"})
		}
	case "/pwd":
		a.view.message("notice", a.space.Cwd)
	case "/diff":
		a.diffPage(0, 0)
	case "/resume":
		if arg == "" {
			a.openResume(false)
		} else {
			a.switchSession(arg, false, -1, "", "Resumed conversation")
		}
	case "/fork":
		a.switchSession("", true, -1, "", "Forked conversation")
	case "/discard-plan":
		a.discardPlan()
	case "/continue":
		a.continuePlan()
	case "/mcp":
		var lines []string
		for _, status := range a.conv.MCPStatuses() {
			label := fmt.Sprintf("connected (%d tools)", status.ToolCount)
			if !status.OK {
				label = a.host.Config.Redact(status.Error)
			}
			lines = append(lines, status.Name+" · "+label)
		}
		a.report("MCP servers", "No MCP servers configured", lines)
	case "/skills":
		a.skillsMenu()

	default:
		a.notice(errors.New("unknown command " + command + " · type /help"))
		a.editor.replace(line)
	}
	return false
}

func (a *app) warnMCPStartup() {
	var failures []string
	for _, status := range a.conv.MCPStatuses() {
		if !status.OK {
			failures = append(failures, status.Name+" · "+a.host.Config.Redact(status.Error))
		}
	}
	if len(failures) > 0 {
		a.view.message("warning", "Warning · MCP startup incomplete\n"+strings.Join(failures, "\n"))
	}
}

func splitCommand(line string) (string, string) {
	i := strings.IndexAny(line, " \t\n")
	if i < 0 {
		return line, ""
	}
	return line[:i], strings.TrimSpace(line[i:])
}

func (a *app) report(title, empty string, lines []string) {
	if len(lines) == 0 {
		a.view.message("notice", empty)
		return
	}
	a.view.message("notice", title+"\n"+strings.Join(lines, "\n"))
}

func (a *app) steer(text string, follow bool) {
	accepted, err := a.conv.QueueAttachments(a.ctx, a.run, text, follow, a.attachments)
	if err != nil && !accepted {
		if a.conv.Session.Active() == nil {
			var draft editor
			draft.restoreImages(text, a.attachments)
			a.pendingDraft.appendDraft(draft)
			a.pendingInput = append(a.pendingInput, text)
			a.attachments = nil
			return
		}
		a.setDraft(text, a.attachments)
		a.notice(err)
		return
	}
	a.attachments = nil
	if err != nil {
		a.notice(fmt.Errorf("input accepted, but saving its display record failed: %w", err))
	}
}

func (a *app) interrupt() {
	if a.run == nil {
		return
	}
	a.cancelTurn()
}

func resumePriority(meta session.Meta) int {
	pending := meta.Pending()
	switch {
	case pending.Plan || pending.Questions != nil && pending.Questions.Blocking > 0:
		return 0
	case pending.Questions != nil && pending.Questions.Async > 0:
		return 1
	default:
		return 2
	}
}

func resumeTitle(meta session.Meta) string {
	parts := []string{localtime.DateTime(meta.Updated)}
	pending := meta.Pending()
	if pending.Plan {
		parts = append(parts, "Plan approval")
	}
	if q := pending.Questions; q == nil {
		parts = append(parts, "Questions unknown")
	} else {
		if q.Blocking > 0 {
			parts = append(parts, fmt.Sprintf("%d blocking", q.Blocking))
		}
		if q.Async > 0 {
			parts = append(parts, fmt.Sprintf("%d async", q.Async))
		}
	}
	if meta.FirstPrompt != "" {
		parts = append(parts, meta.FirstPrompt)
	}
	return strings.Join(append(parts, meta.ID), " · ")
}

func (a *app) openResume(startup bool) {
	found, err := session.List(a.host.Config.Home, a.space.Root)
	if err != nil {
		a.notice(err)
	}
	p := &picker{kind: "resume", title: "Resume a conversation", startup: startup}
	slices.SortStableFunc(found, func(a, b session.Meta) int { return resumePriority(a) - resumePriority(b) })
	for _, item := range found {
		if item.FirstPrompt == "" && resumePriority(item) == 2 {
			continue
		}
		p.items = append(p.items, choice{id: item.ID, label: resumeTitle(item)})
	}
	if len(p.items) == 0 {
		if !startup {
			a.view.message("notice", "No saved conversations in this project")
			return
		}
		p.items = append(p.items, choice{label: "No saved conversations · start a new one"})
	}
	a.picker = p
}

func (a *app) openRewind() {
	p := &picker{kind: "rewind", title: "Edit a previous message", followSelection: true, selected: len(a.prompts) - 1}
	for _, prompt := range a.prompts {
		p.items = append(p.items, choice{label: prompt.text})
	}
	a.picker = p
	a.view.clearScreen()
}
