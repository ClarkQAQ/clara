package terminal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	"clara/pkg/tui"
	"clara/pkg/util/localtime"
)

func (a *app) handle(input tui.Key) bool {
	if a.view.pager != nil {
		a.handlePager(input)
		return false
	}
	input = a.bindKey(input)
	if a.op != nil && a.compaction == nil {
		if input.Code == "escape" || input.Code == "ctrl-c" {
			a.stopOp()
		} else {
			a.operationDraft.key(input)
		}
		return false
	}
	if a.picker == nil && a.question == nil {
		if input.Code == "ctrl-v" {
			a.loadAttachments(nil, "")
			return false
		}
		if input.Code == "ctrl-g" {
			a.manageAttachments()
			return false
		}
	}

	if a.question != nil {
		form := a.question
		if (input.Code == "escape" && !form.editingNotes()) || input.Code == "ctrl-c" {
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
	if input.Code == "ctrl-r" {
		a.openHistorySearch()
		return false
	}
	if a.historyAt >= 0 && (input.Code == "up" || input.Code == "down") {
		a.recall(input.Code)
		return false
	}
	if a.handleSkillMenu(input) {
		return false
	}
	if handled, exit := a.handleCommandMenu(input); handled {
		return exit
	}
	if input.Code != "escape" && a.primed {
		a.primed, a.hint = false, ""
	}
	switch input.Code {
	case "tab":
		if suffix := a.suggestionSuffix(); suffix != "" {
			a.editor.insert(suffix)
			a.historyAt = -1
			a.clearSuggestion()
		}
		return false
	case "ctrl-c":
		if a.busy() {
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
		if a.editor.text == "" && len(a.attachments) == 0 && !a.busy() {
			return true
		}
	case "escape":
		switch {
		case a.busy():
			a.interrupt()
		case a.suggestionResult != nil || a.suggestion != "":
			a.clearSuggestion()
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
		if !a.busy() || (a.runHasPlan && a.mode == prompt.Plan) {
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
		width := max(1, a.view.Width-2)
		if len(a.editor.images) > 0 || strings.Contains(a.editor.text, "\n") || len(tui.Wrap(a.editor.text, width)) > 1 {
			direction := 1
			if input.Code == "up" {
				direction = -1
			}
			a.editor.vertical(direction, width)
			return false
		}
		a.recall(input.Code)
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
	command, _ := splitCommand(line)
	if !strings.HasPrefix(command, "/") || strings.Contains(command[1:], "/") {
		a.recordInput(line)
		a.steer(line, false)
		return false
	}
	spec, arg, known := parseCommand(line)
	if !known {
		a.notice(errors.New("unknown command " + spec.name + " · type /help"))
		a.editor.replace(line)
		return false
	}
	if arg != "" && spec.kind != optionalArgs && spec.kind != requiredArgs {
		a.notice(errors.New("usage: " + spec.name))
		a.editor.replace(line)
		return false
	}
	if arg == "" && a.needsCompletion(spec) {
		a.completeCommand(spec)
		return false
	}
	line = spec.name
	if arg != "" {
		line += " " + arg
	}
	if strings.HasPrefix(spec.name, "/provider") && strings.Contains(arg, "--api-key") {
		a.notice(errors.New("use the hidden API key field"))
		return false
	}
	a.recordInput(line)
	if spec.name == "/exit" {
		return true
	}
	if a.conv == nil {
		return false
	}
	if blocked := a.commandBlockedBy(spec); blocked != "" {
		a.notice(errors.New("finish or cancel " + blocked + " before using " + spec.name))
		a.editor.replace(line)
		return false
	}
	if op, ok := strings.CutPrefix(spec.name, "/terminal "); ok {
		a.terminalCommand(op, arg)
		return false
	}
	switch spec.name {
	case "/help":
		var lines []string
		for _, item := range commands {
			lines = append(lines, fmt.Sprintf("%-19s %s", item.menuLabel(), item.description))
		}
		keys := a.host.Config.TUI
		lines = append(lines, keys.Hint("composer", "complete_command")+" completes a command or opens its subcommands.")
		lines = append(lines, keys.Hint("composer", "toggle_steps")+" opens a read-only transcript. Scroll within a page. ←/→ turn pages. Esc returns to the composer.")
		lines = append(lines, a.hints("Shift+Tab switches Agent/Plan. Esc interrupts. Esc Esc previews previous prompts. Alt+Enter adds a line."),
			keys.Hint("composer", "paste_image")+" pastes an image; "+keys.Hint("composer", "attachments")+" manages attachments.")
		if search := keys.Hint("composer", "history_search"); search != "" {
			lines = append(lines, search+" searches input history.")
		}
		a.view.message("notice", strings.Join(lines, "\n"))
	case "/run cancel":
		a.interrupt()
	case "/queue", "/queue edit":
		a.queueCommand(spec.name, arg)
	case "/queue follow":
		a.steer(arg, true)
	case "/attach":
		paths, ok, err := coding.ImagePaths(arg, a.space.Cwd)
		if err != nil {
			a.notice(err)
			a.editor.replace(line)
			break
		}
		if !ok {
			paths = []string{arg}
		}
		if !a.loadAttachments(paths, line) {
			a.editor.replace(line)
		}
	case "/run answer":
		a.syncQuestions(true, false)
		if a.question == nil {
			a.view.message("notice", "No pending questions.")
		}
	case "/plan":
		a.setPlanMode(true)
	case "/plan propose":
		a.proposePlan()
	case "/plan pause":
		a.pausePlan()
	case "/plan discard":
		a.discardPlan()
	case "/plan continue", "/run continue":
		a.continuePlan(spec.name == "/run continue")
	case "/plan checklist":
		a.openChecklist()
	case "/plan off":
		a.setPlanMode(false)
	case "/run steps":
		a.chooseSteps()
	case "/run output":
		a.chooseOutput()
	case "/model swarm", "/model persistent":
		mode := strings.TrimPrefix(spec.name, "/model ")
		if a.conv.Store.Meta().RuntimeMode == mode {
			mode = ""
		}
		if err := a.conv.Store.SetRuntimeMode(mode); err != nil {
			a.notice(err)
		} else {
			a.clearSuggestion()
		}
	case "/provider", "/provider list", "/provider show", "/provider add", "/provider edit", "/provider remove",
		"/model list", "/model show", "/model add", "/model edit", "/model remove", "/model fetch":
		req, err := ParseCatalog(strings.Fields(line[1:]), false)
		if err == nil {
			err = a.openCatalog(*req, false)
		}
		if err != nil {
			a.notice(err)
		}
	case "/model", "/model set":
		a.chooseModel(arg)
	case "/cloud login", "/cloud logout":
		a.cloudCommand(spec.name, arg)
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
		a.clearSuggestion()
		mode := a.mode
		count := a.conv.Store.CompactionCount()
		a.compaction = &compactionQueue{attachments: make(map[string][]session.Attachment)}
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
	case "/config":
		a.editConfig(nil)
	case "/terminal":
		a.terminalCommand("list", "")
	case "/pwd":
		a.view.message("notice", a.space.Cwd)
	case "/resume":
		if arg == "" {
			a.openResume(false)
		} else {
			a.switchSession(arg, false, -1, "", "Resumed conversation")
		}
	case "/fork":
		a.switchSession("", true, -1, "", "Forked conversation")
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
		a.notice(errors.New("unknown command " + spec.name + " · type /help"))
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

func (a *app) busy() bool {
	return a.run != nil || a.compaction != nil
}

func (a *app) steer(text string, follow bool) {
	if a.compaction != nil {
		a.queueDuringCompaction(text, follow)
		return
	}
	if a.run == nil {
		a.start(text)
		return
	}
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
	if a.compaction != nil {
		a.compaction.interrupted = true
		a.stopOp()
	} else if a.run != nil {
		a.cancelTurn()
	}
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
	found, err := session.ListContext(a.host.Config.Timeouts.Context(a.ctx), a.host.Config.Home, a.space.Root)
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
