package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/devices/code/loginui"
	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/mcp"
	plantool "clara/pkg/tool/plan"
	questiontool "clara/pkg/tool/question"
	"clara/pkg/tui"
	"golang.org/x/term"
)

type Options struct {
	Catalog       *CatalogRequest
	Input, Output *os.File
	Host          coding.Host      `do:""`
	Workspace     coding.Workspace `do:""`
	Resume        string
	PickSession   bool
	Version       string
}

type app struct {
	historySearch        searchState
	runHistoryStart      int
	stepHistoryStart     int
	resyncNeeded         bool
	goalMarkerSequence   uint64
	runGoalMarkers       []string
	runHasPlan           bool
	runPlanning          bool
	checklist            *plantool.State
	ctx                  context.Context
	options              Options
	view                 painter
	title                terminalTitle
	host                 coding.Host
	space                coding.Workspace
	conv                 *coding.Conversation
	editor               editor
	promptTip            string
	suggestion           string
	suggestionResult     <-chan string
	mode                 prompt.Mode
	run                  *core.Run
	events               <-chan runEvent
	stopRun              context.CancelFunc
	op                   <-chan operationResult
	stopOp               context.CancelFunc
	opLabel              string
	compaction           *compactionQueue
	loginLink            <-chan string
	mcpProgress          <-chan mcp.StartupProgress
	picker               *picker
	pagerLines           int
	setup                *setupForm
	loginForm            *loginui.Form
	question             *questionForm
	questionForms        map[string]*questionForm
	retryAnswer          *questionForm
	window               *terminalPane
	windowUpdates        <-chan windowUpdate
	windowRaw            atomic.Bool
	attachments          []session.Attachment
	submittedPromptCells []session.Cell
	pendingDraft         editor
	attachmentResults    <-chan attachmentResult

	prompts        []rewindPrompt
	loadedTurns    int
	historyAt      int
	historyDraft   editor
	inputHistory   []session.InputHistoryEntry
	historyLoaded  bool
	hint           string
	primed         bool
	stream         string
	committedRows  []string
	reflow         bool
	resizeUntil    time.Time
	commandMenu    commandMenu
	skillMenu      skillMenu
	pendingInput   []string
	operationDraft editor
	activity       activityState
	thoughts       session.Thoughts
	toolGroup      []session.ToolActivity
	lastAnimation  time.Time
	streamID       string
	sawText        bool
	dirty          bool
}

type runEvent struct {
	gap      bool
	snapshot *session.Turn
	event    core.Event
	err      error
	done     bool
	plan     string
}

type rewindPrompt struct {
	turn int
	text string
}

type operationResult struct {
	catalogDone  func()
	cloudCommand string
	search       *searchState
	picker       *picker
	pagerLines   int
	conv         *coding.Conversation
	resumed      bool
	compacted    bool
	draft        string
	label        string
	err          error
	attachments  []session.Attachment
	plan         string
	planSource   string
	planID       string
}

func Run(ctx context.Context, options Options) (err error) {
	in, out := options.Input, options.Output
	if !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) || os.Getenv("TERM") == "dumb" {
		return errors.New("clara-code needs an interactive terminal (use clara-code acp for stdio)")
	}
	ctx, cancel := context.WithCancel(options.Host.Config.Timeouts.Context(ctx))
	defer cancel()
	a := &app{ctx: ctx, options: options, host: options.Host, space: options.Workspace,
		mode: prompt.Execute, dirty: true}
	a.view = painter{Screen: tui.Screen{Output: out, Color: true}}
	a.configureUI()
	if _, set := os.LookupEnv("NO_COLOR"); set {
		a.view.Color = false
	}
	defer func() {
		cancel()
		if a.op != nil {
			if result := <-a.op; result.conv != nil && result.conv != a.conv {
				err = errors.Join(err, result.conv.Close())
			}
		}
		if a.conv != nil {
			err = errors.Join(err, a.conv.Close())
		}
	}()
	restore, err := tui.SetupTerminal(in, out)
	if err != nil {
		return err
	}
	resizes := make(chan os.Signal, 1)
	stopResizes := tui.ResizeEvents(resizes)
	defer stopResizes()
	if err := a.resize(); err != nil {
		return errors.Join(err, restore())
	}
	enableKeys, restoreKeys := tui.KeyboardMode()
	defer func() {
		err = errors.Join(err, a.closePager(), a.view.Finish(restoreKeys), a.title.close(out), restore())
	}()
	a.title.screen = os.Getenv("STY") != ""
	a.view.SetCursorVisible(false)
	a.view.Buffer.WriteString(enableKeys)
	a.view.Buffer.WriteString("\x1b[?2004h")
	if options.Catalog != nil {
		if err := a.openCatalog(*options.Catalog, false); err != nil {
			return err
		}
	} else if !options.PickSession && options.Resume == "" && a.host.Models == nil && a.host.Config.NeedsSetup() {
		a.openSetup()
	} else {
		a.startup()
	}

	keys := make(chan tui.Key, 256)
	inputErr := make(chan error, 1)
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		tui.ReadInput(ctx, in, keys, inputErr, resizes, &a.windowRaw)
	}()
	defer func() {
		cancel()
		<-inputDone
	}()
	ticks := time.NewTicker(time.Second / 45)
	defer ticks.Stop()
	if err := a.draw(); err != nil {
		return err
	}
	if err := a.updateTitle(time.Now()); err != nil {
		return err
	}
	for {
		// Attaching a terminal changes the input stream to raw shell bytes.
		windows := a.windowUpdates
		if a.view.pager != nil {
			windows = nil
		}
		select {
		case <-ctx.Done():
			return nil
		case input, ok := <-keys:
			if !ok {
				select {
				case err := <-inputErr:
					return err
				default:
					return nil
				}
			}
			if a.window != nil {
				a.windowKey(input)
			} else if a.loginForm != nil {
				a.handleLogin(input)
			} else if a.setup != nil {
				if a.handleSetup(input) {
					return nil
				}
				if a.setup == nil && a.picker == nil && a.conv == nil {
					if a.options.Catalog != nil {
						return nil
					}
					a.startup()
				}
			} else if a.handle(input) {
				return nil
			}
			a.dirty = true
		case <-resizes:
			if err := a.resize(); err != nil {
				return err
			}
		case result := <-a.attachmentResults:
			a.acceptAttachments(result)
			a.dirty = true
		case update := <-windows:
			a.windowUpdates = nil
			a.acceptWindow(update)
		case event := <-a.events:
			a.onRunEvent(event)
			a.dirty = true
		case text := <-a.suggestionResult:
			a.suggestionResult = nil
			a.suggestion = tui.Clean(text)
			a.dirty = true
		case progress := <-a.mcpProgress:
			name := tui.SingleLine(progress.Name)
			a.opLabel = "Starting MCP server " + name
			if progress.Total > 1 {
				a.opLabel = fmt.Sprintf("Starting MCP servers (%d/%d) · %s", progress.Completed, progress.Total, name)
			}
			a.dirty = true
		case message := <-a.loginLink:
			a.view.message("notice", message)
			a.dirty = true
		case result := <-a.op:
			a.op = nil
			a.loginLink = nil
			a.mcpProgress = nil
			a.stopOp()
			a.stopOp = nil
			a.opLabel = ""
			if result.compacted {
				a.view.cell(compactionCell())
			}
			if result.search != nil {
				a.historySearch = *result.search
			}
			if result.catalogDone != nil {
				result.catalogDone()
			} else if a.compaction != nil {
				a.finishCompaction(result.err)
			} else if result.cloudCommand != "" {
				a.finishCloudCommand(result)
			} else if result.picker != nil {
				a.applyPicker(result)
				if result.err != nil {
					a.notice(result.err)
				}
				a.editor.insert(a.operationDraft.text)
				a.operationDraft.replace("")
			} else if result.err != nil {
				if a.conv == nil && !a.options.PickSession {
					if errors.Is(result.err, context.Canceled) {
						return nil
					}
					return result.err
				}
				a.notice(result.err)
				a.editor.insert(a.operationDraft.text)
				a.operationDraft.replace("")
				if result.plan != "" {
					a.confirmPlan(result.plan)
				}
				if a.conv == nil && a.options.PickSession {
					a.openResume(true)
				}
			} else if result.conv != nil {
				if err := a.install(result); err != nil {
					return err
				}
				if result.planID != "" {
					a.implementPlan(result.planSource, result.planID)
				}
			} else if result.label != "" {
				a.view.message("notice", result.label)
				a.editor.insert(a.operationDraft.text)
				a.operationDraft.replace("")
			}
			a.dirty = true
		case <-ticks.C:
			now := time.Now()
			a.pollWindow(now)
			animate := a.run != nil || a.op != nil || len(a.toolGroup) > 0 || a.predicting() && setting.Enabled(a.view.animate)
			if animate && now.Sub(a.lastAnimation) >= a.animationInterval() {
				a.lastAnimation = now
				a.dirty = true
			}
			if a.dirty && now.After(a.resizeUntil) {
				if err := a.draw(); err != nil {
					return err
				}
			}
			if err := a.updateTitle(now); err != nil {
				return err
			}
		}
	}
}

func (a *app) startup() {
	if a.options.PickSession {
		a.openResume(true)
		return
	}
	label := ""
	if a.options.Resume != "" {
		label = "Resumed conversation"
	}
	a.conversationOperation("Opening conversation", func(ctx context.Context, report func(mcp.StartupProgress)) operationResult {
		return a.open(ctx, a.options.Resume, false, -1, "", label, report)
	})
}

func (a *app) resize() error {
	width, height, err := term.GetSize(int(a.options.Output.Fd()))
	if err != nil {
		return err
	}
	width, height = max(1, width), max(1, height)
	if width == a.view.Width && height == a.view.Height {
		return nil
	}
	if a.view.Width != 0 {
		a.reflow = true
		a.resizeUntil = time.Now().Add(100 * time.Millisecond)
		a.editor.motion.Reset()
		if a.question != nil {
			for i := range a.question.drafts {
				a.question.drafts[i].notes.motion.Reset()
			}
		}
		if a.picker != nil && a.picker.kind == "rewind" {
			a.picker.followSelection = true
		}
	}
	a.view.Width, a.view.Height = width, height
	a.dirty = true
	return nil
}

func (a *app) open(ctx context.Context, id string, fork bool, at int, draft, label string, report func(mcp.StartupProgress)) operationResult {
	space := a.options.Workspace
	var store *session.Store
	var err error
	switch {
	case fork:
		space = a.conv.Workspace
		store, err = a.conv.Store.Fork(ctx, at)
	case id != "":
		store, err = session.OpenContext(a.host.Config.Timeouts.Context(ctx), a.host.Config.Home, id, space.Root)
		if err == nil {
			space, err = coding.ResolveWorkspace(store.Meta().Cwd)
			if err == nil && space.Root != store.Meta().Project {
				err = errors.New("the session's project directory changed")
			}
		}
	default:
		space = a.space
		profile := a.host.Config.DefaultModel
		store = session.NewDraft(a.host.Config.Home, session.Meta{
			Project: space.Root, Cwd: space.Cwd, Model: profile, Effort: string(a.host.Config.Models[profile].Effort),
		})
	}
	if err != nil {
		if store != nil {
			err = errors.Join(err, store.Close())
		}
		return operationResult{err: err}
	}
	next, err := a.host.OpenWithMCPProgress(ctx, space, store, report)
	if err != nil {
		return operationResult{err: err}
	}
	if ctx.Err() != nil {
		return operationResult{err: errors.Join(ctx.Err(), next.Close())}
	}
	return operationResult{conv: next, draft: draft, label: label, resumed: id != ""}
}

func (a *app) install(result operationResult) error {
	a.clearSuggestion()
	a.historySearch = searchState{}
	if a.conv != nil {
		if err := a.conv.Close(); err != nil {
			a.notice(err)
		}
		a.view.resetHistory()
	}
	a.conv, a.space = result.conv, result.conv.Workspace
	a.host = a.conv.Host
	a.host.Config = a.conv.CurrentConfig()
	a.pagerLines = 0
	tips := PromptTips(a.host.Config.TUI)
	a.promptTip = tips[rand.IntN(len(tips))]
	a.configureUI()
	a.windowUpdates = nil
	a.toolGroup = nil
	a.historyAt = -1
	a.hint, a.primed = "", false
	a.picker = nil
	a.commandMenu = commandMenu{}
	a.activity.retry = nil
	if result.plan == "" {
		a.setDraft(result.draft, result.attachments)
		a.restoreReturnedInputs()
	}
	meta := a.conv.Store.Meta()
	a.syncPlanMode(meta)
	a.checklist = nil
	a.view.welcome(a.options.Version, modelLabel(meta), a.space.Cwd)
	if err := a.loadInputHistory(); err != nil {
		a.view.rememberCell(session.Cell{Kind: "error", Text: a.host.Config.Redact(err.Error())})
	}
	seedHistory := len(a.inputHistory) == 0
	a.prompts = nil
	a.goalMarkerSequence = 0
	if meta.LegacyPathContext {
		a.view.remember("notice", "Paths now refer to the real filesystem. Older /foo paths referred to the project root; read the intended target again before editing.")
	}
	goalMarkers := a.conv.Store.GoalMarkers()
	if len(goalMarkers) > 0 {
		a.goalMarkerSequence = goalMarkers[len(goalMarkers)-1].Sequence
	}
	boundary := transcriptBoundaries(meta, a.conv.Store.Compactions(), goalMarkers, a.conv.Store.ModelChanges())
	count := a.conv.Store.TurnCount()
	a.loadedTurns = count
	a.view.archive = a.conv.Store
	if result.resumed {
		a.view.resumedTurns = count
	}
	for i := 0; i <= count; i++ {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		for _, cell := range boundary(i) {
			a.view.rememberCell(cell)
		}
		if i == count {
			break
		}
		turn, err := a.conv.Store.ReadTurn(i)
		if err != nil {
			a.view.rememberCell(session.Cell{Kind: "error", Text: a.host.Config.Redact(err.Error())})
			continue
		}
		if !turn.Internal {
			a.prompts = append(a.prompts, rewindPrompt{turn: i, text: turn.Prompt})
			if seedHistory && i >= count-1000 {
				a.inputHistory = append(a.inputHistory, session.InputHistoryEntry{SessionID: a.conv.Session.ID(), Text: turn.Prompt, Attachments: turn.Attachments})
			}
		}
		for _, cell := range savedTurnCells(turn, result.resumed) {
			a.view.rememberCell(cell)
		}
		a.view.archiveThrough(i + 1)
	}
	a.restoreCommands(result.resumed)
	a.view.paintHistory()
	switch result.label {
	case "", "Cleared conversation", "Rewound conversation", "Forked conversation":
	default:
		a.view.message("notice", result.label+" · "+meta.ID)
	}
	a.warnMCPStartup()
	if a.host.Config.CloudWarning != "" {
		a.view.message("warning", a.host.Config.CloudWarning)
	}
	if a.host.Config.CloudError != nil {
		a.notice(a.host.Config.CloudError)
	}
	a.editor.insert(a.operationDraft.text)
	a.operationDraft.replace("")
	a.question, a.retryAnswer, a.questionForms = nil, nil, nil
	a.syncQuestions(true, false)
	if result.planID == "" && a.question == nil {
		if a.modelMissing() {
			a.modelPicker("")
		} else {
			a.confirmPendingPlan()
		}
	}
	return nil
}

func (a *app) operation(label string, work func(context.Context) operationResult) {
	ctx, cancel := context.WithCancel(a.ctx)
	out := make(chan operationResult, 1)
	a.operationDraft.replace("")
	if a.run == nil {
		a.activity.start()
	}
	a.op, a.stopOp, a.opLabel = out, cancel, label
	go func() { out <- work(ctx) }()
}

func (a *app) conversationOperation(label string, work func(context.Context, func(mcp.StartupProgress)) operationResult) {
	updates := make(chan mcp.StartupProgress, 1)
	a.mcpProgress = updates
	a.operation(label, func(ctx context.Context) operationResult {
		return work(ctx, func(progress mcp.StartupProgress) {
			// The connection loop is the sole sender. Replace any unread update.
			select {
			case <-updates:
			default:
			}
			updates <- progress
		})
	})
}

func (a *app) switchSession(id string, fork bool, at int, draft, label string, attachments ...session.Attachment) {
	if a.conv != nil && id == a.conv.Session.ID() {
		a.picker = nil
		return
	}
	a.picker = nil
	a.conversationOperation(label, func(ctx context.Context, report func(mcp.StartupProgress)) operationResult {
		result := a.open(ctx, id, fork, at, draft, label, report)
		result.attachments = attachments
		return result
	})
}

func (a *app) start(text string) {
	files := slices.Clone(a.attachments)
	a.startTurn([]session.Cell{promptCell(text, files)}, "", a.mode == prompt.Plan, false, func(ctx context.Context) (*core.Run, error) {
		return a.conv.StartWithAttachments(ctx, a.mode, text, files)
	})
	if a.run == nil {
		a.restoreDraft(text, files)
	} else {
		a.attachments = nil
	}
}

func (a *app) startTurn(inputs []session.Cell, visiblePrompt string, planning, tracked bool, start func(context.Context) (*core.Run, error)) {
	a.clearSuggestion()
	state, err := a.conv.Store.Load(a.ctx, a.conv.Session.ID())
	if err != nil {
		a.notice(err)
		return
	}
	cursor := uint64(0)
	if n := len(state.Events); n > 0 {
		cursor = state.Events[n-1].Sequence
	}
	ctx, cancel := context.WithCancel(a.ctx)
	compactions := a.conv.Store.CompactionCount()
	run, err := start(ctx)
	a.syncModelConfig()
	if a.conv.Store.CompactionCount() != compactions {
		a.view.cell(compactionCell())
	}
	a.syncGoalMarkers()
	if err != nil {
		cancel()
		a.notice(err)
		return
	}
	a.run, a.stopRun = run, cancel
	a.runHasPlan, a.runPlanning = tracked, planning
	a.submittedPromptCells = inputs
	a.activity.start()
	a.toolGroup = nil
	a.runGoalMarkers = nil
	a.streamID = ""
	if change, ok := a.conv.Store.ModelChangeForRun(run.ID); ok {
		for _, cell := range modelChangeCells(change.Previous, change.Current) {
			a.view.cell(cell)
		}
	}
	a.runHistoryStart = a.view.droppedCells + len(a.view.history)
	if visiblePrompt != "" {
		a.view.cell(promptCell(visiblePrompt, nil))
	}
	for _, cell := range inputs {
		a.view.cell(cell)
		a.replayAttachments(cell.Attachments)
	}
	events := make(chan runEvent, 128)
	a.events = events
	conversation := a.conv.Session
	go watch(ctx, conversation, a.conv.Store, run, cursor, planning, events)
}

func watch(ctx context.Context, conversation *core.Session, store *session.Store, run *core.Run, cursor uint64, planning bool, out chan<- runEvent) {
	send := func(event runEvent) bool {
		select {
		case out <- event:
			return true
		case <-ctx.Done():
			return false
		}
	}
	toolInput := false
	for {
		event, err := conversation.NextEvent(ctx, cursor)
		var gap *core.GapError
		switch {
		case errors.As(err, &gap):
			toolInput = false
			cursor = gap.Earliest - 1
			if !send(runEvent{gap: true}) {
				return
			}
			if snapshot := store.ActiveTurn(); snapshot != nil && snapshot.ID == run.ID {
				if !send(runEvent{snapshot: snapshot}) {
					return
				}
				cursor = max(cursor, snapshot.Cursor)
			}
			continue
		case err != nil:
			send(runEvent{err: err, done: true})
			return
		}
		cursor = event.Sequence
		if event.RunID != run.ID {
			continue
		}
		switch event.Kind {
		case "run.completed", "run.cancelled", "run.failed":
			_, err := run.Wait(ctx)
			update := runEvent{event: event, err: err, done: true}
			if planning && event.Kind == "run.completed" && err == nil {
				if plan := store.Meta().PendingPlan; plan != nil && plan.ID == run.ID {
					_, update.plan, _ = store.PlanDocument(ctx, plan.ID, true)
				}
			}
			send(update)
			return
		case "tool_input_start", "tool_input_delta":
			// Only the transition affects the display. The animation ticks independently.
			if toolInput {
				continue
			}
			toolInput = true
		case "input.delivered", "text_start", "text_delta", "text_end", "reasoning_start", "reasoning_delta", "reasoning_end",
			"tool.activity", "tool.result", "step.completed", session.ChecklistKind, "team", "runtime",
			"model.started", "model.responding", "model.retry", "model.stream_reset", "model.error", session.ContextCompactedKind, session.GoalUpdatedKind:
			toolInput = false
		default:
			continue
		}
		if !send(runEvent{event: event}) {
			return
		}
	}
}

func (a *app) onRunEvent(update runEvent) {
	if update.gap {
		a.resyncNeeded = true
		return
	}
	if update.snapshot != nil {
		a.resyncNeeded = true
		a.reloadRunDisplay(update.snapshot)
		return
	}
	if update.done {
		run := a.run
		deadline := errors.Is(update.err, context.DeadlineExceeded) || (a.activity.failure != nil && a.activity.failure.Kind == "timeout")
		cancelled := !deadline && (update.event.Kind == "run.cancelled" || errors.Is(update.err, context.Canceled))
		a.finishTools(cancelled)
		if a.resyncNeeded {
			if turn, err := a.conv.Store.ReadTurn(a.conv.Store.TurnCount() - 1); err == nil && a.run != nil && turn.ID == a.run.ID {
				a.reloadRunDisplay(&turn)
				a.stream = ""
			}
			a.resyncNeeded = false
		}
		a.finishThoughts(update.event.At)
		a.flushStream()
		a.checklist = nil
		a.sawText = false
		a.activity.retry = nil
		a.stopRun()
		a.events, a.stopRun, a.run = nil, nil, nil
		a.restoreReturnedInputs()
		a.runHasPlan, a.runPlanning = false, false
		for ; a.loadedTurns < a.conv.Store.TurnCount(); a.loadedTurns++ {
			turn, err := a.conv.Store.ReadTurn(a.loadedTurns)
			if err != nil {
				a.notice(err)
				continue
			}
			if !turn.Internal {
				a.prompts = append(a.prompts, rewindPrompt{turn: a.loadedTurns, text: turn.Prompt})
			}
			if turn.ID != run.ID {
				continue
			}
			for _, cell := range turn.Cells {
				if cell.Kind == session.GoalUpdatedKind {
					a.showRunGoalMarker(cell)
				}
			}
			if update.event.Kind == "run.completed" && update.err == nil && turn.PlanCompleted {
				a.view.cell(planCompletedCell(turn))
			}
		}
		switch {
		case cancelled:
			a.view.message("notice", "Interrupted")
		case update.err != nil:
			a.runError(update.err)
			if a.editor.text == "" && len(a.pendingInput) == 0 {
				a.prependInputs(a.submittedPromptCells)
			}
		}
		a.submittedPromptCells = nil
		a.activity = activityState{}
		a.view.archiveThrough(a.loadedTurns)
		a.syncGoalMarkers()
		if form := a.retryAnswer; form != nil {
			a.retryAnswer = nil
			a.submitQuestions(form)
			if a.run != nil {
				return
			}
		}
		a.syncQuestions(false, true)
		if len(a.pendingInput) > 0 {
			draft := a.editor
			a.editor = editor{}
			next := a.pendingDraft
			a.pendingInput = nil
			a.pendingDraft = editor{}
			a.attachments = next.imageAttachments()
			a.start(next.text)
			if a.run != nil {
				a.editor = draft
			} else {
				a.editor.appendDraft(draft)
			}
			a.syncDraftImages()
		} else if update.plan != "" {
			a.confirmPlan(update.plan)
			a.conv.CancelSuggestion()
		} else if update.event.Kind == "run.completed" && update.err == nil && a.question == nil {
			ready := make(chan string, 1)
			if a.conv.Suggest(run, func(_ context.Context, text string) { ready <- text }) {
				a.suggestionResult = ready
			}
		} else {
			a.conv.CancelSuggestion()
		}
		return
	}
	event := update.event
	planning := a.runPlanning
	switch event.Kind {
	case "input.delivered":
		a.showDeliveredInputs(event)
	case "model.responding":
		a.activity.retry = nil
	case "model.started":
		a.thoughts = nil
		a.activity.startStep()
		a.stepHistoryStart = a.view.droppedCells + len(a.view.history)
		a.streamID = ""
	case "text_start", "text_delta":
		a.activity.thinking = false
		var part model.StreamPart
		if json.Unmarshal(event.Data, &part) != nil {
			break
		}
		if !planning && a.streamID != "" && a.streamID != part.ID {
			a.flushStream()
		}
		a.streamID = part.ID
		a.activity.retry = nil
		if event.Kind == "text_start" || part.Delta == "" {
			break
		}
		a.sawText = true
		if !planning {
			part.Delta = tui.Clean(part.Delta)
		}
		a.stream += part.Delta
		if strings.TrimSpace(part.Delta) != "" {
			a.activity.lastText = time.Now()
		}
	case "text_end":
		var part model.StreamPart
		if json.Unmarshal(event.Data, &part) == nil && (a.streamID == part.ID || a.streamID == "") {
			if !planning {
				a.flushStream()
			}
			a.streamID = ""
		}
	case "reasoning_start", "reasoning_delta", "reasoning_end":
		a.activity.thinking = event.Kind != "reasoning_end"
		if a.activity.thinking {
			a.activity.lastText = time.Time{}
		}
		if event.Truncated {
			a.resyncNeeded = true
			break
		}
		var part model.StreamPart
		if json.Unmarshal(event.Data, &part) == nil {
			if cell := a.thoughts.Observe(event, part); cell.Text != "" {
				a.commitSteps([]session.Cell{cell})
			}
			a.activity.retry = nil
		}
	case "model.retry":
		a.activity.thinking = false
		var retry session.RetryStatus
		if json.Unmarshal(event.Data, &retry) == nil {
			a.activity.retry = &retry
			a.activity.retryUntil = time.Now().Add(time.Duration(retry.DelayMS) * time.Millisecond)
		}
	case "model.stream_reset":
		a.discardStream()
	case "model.error":
		a.activity.thinking = false
		var failure session.Failure
		if json.Unmarshal(event.Data, &failure) == nil {
			a.activity.failure = &failure
		}
	case "tool_input_start", "tool_input_delta":
		a.activity.thinking = false
		a.activity.lastText = time.Time{}
		a.activity.retry = nil
	case "tool.activity":
		a.activity.thinking = false
		var activity session.ToolActivity
		if json.Unmarshal(event.Data, &activity) == nil {
			a.onToolActivity(activity)
		}
	case session.ContextCompactedKind:
		a.flushStream()
		a.view.cell(compactionCell())
	case "step.completed":
		a.finishThoughts(event.At)
		a.activity.retry = nil
		var response model.Response
		if json.Unmarshal(event.Data, &response) == nil {
			if planning && (!a.sawText || a.stream != "") {
				a.stream = response.Content.Text()
			} else if !a.sawText {
				a.stream = tui.Clean(response.Content.Text())
			}
		}
		a.flushStream()
		a.sawText = false
		a.syncQuestions(false, true)
	case "tool.result":
		var result model.ToolResultContent
		if json.Unmarshal(event.Data, &result) == nil && questiontool.IsTool(result.ToolName) {
			cell := session.ToolOutput(result)
			if cell.Text != "" {
				a.view.message(cell.Kind, cell.Text)
			}
		}
	case session.ChecklistKind:
		if plan := session.ParseChecklist(event.Data, a.checklist); plan != nil {
			a.updateChecklist(plan)
		}
	case session.GoalUpdatedKind:
		var cell session.Cell
		if json.Unmarshal(event.Data, &cell) == nil && cell.Kind == session.GoalUpdatedKind {
			a.showRunGoalMarker(cell)
		}
	case "team", "runtime":
		if label := activityLabel(event.Kind, string(event.Data)); label != "" {
			a.view.message("activity", label)
		}
	}
}

func (a *app) discardStream() {
	a.thoughts = nil
	a.activity.thinking = false
	history := a.view.history
	start := min(len(history), max(0, a.stepHistoryStart-a.view.droppedCells))
	retained := slices.DeleteFunc(history[start:], func(cell session.Cell) bool {
		if cell.Kind != "assistant" && cell.Kind != session.ProposedPlanKind && cell.Kind != session.ThoughtKind {
			return false
		}
		a.view.sourceBytes -= len(cell.Text)
		return true
	})
	a.view.history = history[:start+len(retained)]
	a.reflow = a.reflow || len(a.committedRows) > 0 || len(a.view.history) != len(history)
	a.stream, a.streamID, a.sawText = "", "", false
	a.committedRows = nil
	a.activity.lastText, a.activity.header = time.Time{}, ""
}

func (a *app) streamCells(streaming bool) []session.Cell {
	if a.stream == "" {
		return nil
	}
	if a.runPlanning {
		return session.PlanCells(a.stream, streaming)
	}
	return []session.Cell{{Kind: "assistant", Text: a.stream}}
}

func (a *app) flushStream() {
	if a.stream == "" {
		return
	}
	cells := a.streamCells(false)
	if len(a.committedRows) > 0 {
		for _, cell := range cells {
			a.view.remember(cell.Kind, tui.Clean(cell.Text))
		}
		a.view.rebuild()
	} else {
		for _, cell := range cells {
			a.view.message(cell.Kind, cell.Text)
		}
	}
	a.stream, a.committedRows = "", nil
}

func (a *app) notice(err error) {
	a.view.message("error", a.host.Config.Redact(err.Error()))
}

func (a *app) draw() error {
	a.dirty = false
	p := &a.view
	if p.pager != nil {
		return p.pager.draw(p)
	}
	if a.reflow {
		if a.picker != nil && a.picker.kind == "rewind" {
			p.clearScreen()
		} else {
			p.rebuild()
		}
		a.committedRows = nil
		a.reflow = false
	}
	if a.window != nil {
		return p.frame(a.windowLayout())
	}
	pane := a.pane()
	height := p.ContentHeight()
	pane = pane.Slice(0, height)
	var tail []string
	if a.stream != "" {
		rows := a.streamDisplayRows()
		live := max(1, min(5, height-len(pane.Rows)))
		commitTo := max(0, len(rows)-live)
		// A later cell in a wrapped Markdown row can change a line already in scrollback.
		committed := len(a.committedRows)
		if commitTo < committed || !slices.Equal(rows[:committed], a.committedRows) {
			p.rebuild()
			committed = 0
		}
		if commitTo > committed {
			p.commit(rows[committed:commitTo]...)
		}
		a.committedRows = rows[:commitTo]
		available := max(0, height-len(pane.Rows))
		tail = rows[commitTo:]
		if len(tail) > available {
			tail = tail[len(tail)-available:]
		}
	}
	if len(tail) > 0 {
		pane = pane.Prepend(tail)
	}
	return p.frame(pane)
}

func (a *app) pane() tui.Layout {
	p := &a.view
	if a.loginForm != nil {
		return a.loginForm.Layout(&p.Screen, a.hints(loginui.Help))
	}
	if a.setup != nil {
		return a.setup.layout(p, a.hints)
	}
	if a.picker != nil {
		if a.picker.history != nil {
			return a.historySearchLayout()
		}
		if a.picker.kind == planPicker {
			return tui.Layout{Rows: a.planPickerRows()}
		}
		if a.picker.kind == checklistPicker {
			return tui.Layout{Rows: a.checklistPanelRows()}
		}
		if a.picker.kind == "skills" || a.picker.kind == "skill-toggle" {
			return a.skillPickerLayout()
		}
		if a.picker.kind == "output" || a.picker.message != nil {
			return tui.Layout{Rows: a.previewRows()}
		}
		if a.picker.kind == "rewind" {
			return tui.Layout{Rows: a.rewindRows()}
		}
		help := "↑/↓ Select   Enter Confirm   Esc Back"
		switch a.picker.kind {
		case "setup":
			help = "↑/↓ Select   Enter Continue   Esc Exit"
		case "config":
			help = "↑/↓ Select   Enter Edit   Esc Close"
		case "config-value":
			help = "↑/↓ Select   Enter Save   Esc Back"
		case "search":
			help = "↑/↓ Select   Enter Open   Esc Back"
		}
		if menu := a.picker.config; menu != nil && menu.editor.HasProject {
			target := "Project"
			if menu.editor.Project {
				target = "Global"
			}
			help = "Tab " + target + "   " + help
		}
		if a.picker.number != nil && a.picker.selected == 1 {
			return a.picker.numberLayout(p, a.hints(help))
		}
		return tui.Layout{Rows: a.picker.rows(p, a.hints(help))}
	}
	if a.question != nil {
		if p.ContentHeight() > 3 && a.conv != nil {
			meta := a.conv.Store.Meta()
			if meta.Plan != nil || a.run != nil && meta.RuntimeMode == core.Persistent {
				view := a.question.layoutWithin(p, p.ContentHeight()-1)
				view.Rows = append(view.Rows, a.statusLine())
				return view
			}
		}
		return a.question.layout(p)
	}
	if a.conv == nil && a.op != nil && !a.options.PickSession {
		return tui.Layout{Rows: a.activityRows(time.Now())}
	}
	height := p.ContentHeight()
	matches := a.menuMatches()
	skillsVisible := a.skillMatches()
	chrome := min(3, max(0, height-1))
	borderRows := min(2, height-1)
	now := time.Now()
	placeholder := a.promptTip
	var suffix string
	if a.predicting() {
		placeholder = p.indicator(now) + " Predicting…"
	} else if len(matches) == 0 && !skillsVisible {
		suffix = a.suggestionSuffix()
	}
	input := p.inputBox(a.editor, placeholder, suffix, min(7, max(1, height-chrome)), borderRows)
	var footer []string
	if len(matches) > 0 {
		menuHeight := max(0, height-len(input.Rows))
		footer = a.commandRows(menuHeight)
	} else if skillsVisible {
		footer = a.skillRows(max(0, height-len(input.Rows)))
	} else if height > 3 {
		footer = []string{a.statusLine()}
	}
	var lines []string
	hasActivity := false
	maxRows := max(0, height-len(input.Rows)-len(footer))
	ordinary := a.op == nil && a.activity.retry == nil && a.activity.failure == nil
	// Providers can buffer a tool call while the preceding text block is still open.
	showActivity := !ordinary || now.Sub(a.activity.lastText) >= time.Second
	if len(a.toolGroup) > 0 {
		hint := ""
		if ordinary && a.run != nil {
			hint = a.interruptHint()
		}
		tools, active := p.toolGroupRows(a.toolGroup, now, hint)
		lines = append(lines, tools...)
		showActivity = !ordinary || !active
	}
	if ordinary && a.activity.thinking {
		if pending := a.thoughts.Pending(now); len(pending) > 0 {
			lines = append(lines, p.thoughtPreview(pending[len(pending)-1].Text, now, a.interruptHint()), "")
			showActivity = false
		}
	}
	if showActivity {
		activity := a.activityRows(now)
		hasActivity = len(activity) > 0
		lines = append(lines, activity...)
	}
	if summary := a.backgroundSummary(); summary != "" && !hasActivity {
		lines = append(lines, p.Style(tui.Dim, tui.Truncate("  "+summary, p.Width)), "")
	}
	lines = append(lines, a.queueRows()...)
	if len(lines) > maxRows {
		lines = lines[len(lines)-maxRows:]
	}
	view := tui.Layout{Rows: lines}
	view.Append(input)
	view.Rows = append(view.Rows, footer...)
	return view
}

const persistentLabel = "Persistent"

func runtimeLabel(mode, effort string) string {
	switch mode {
	case core.Swarm:
		return "Swarm"
	case core.Persistent:
		return persistentLabel
	}
	return effort
}

func modelLabel(meta session.Meta) string {
	return modelWithProvider(meta, runtimeLabel(meta.RuntimeMode, meta.Effort))
}

func modelWithProvider(meta session.Meta, effort string) string {
	if meta.Model == "" {
		return "No model"
	}
	label := strings.TrimSpace(meta.Model + " " + effort)
	if meta.Provider != "" {
		label += " · " + meta.Provider
	}
	return tui.SingleLine(label)
}
