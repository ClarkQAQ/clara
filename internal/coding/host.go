package coding

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/mcp"

	"clara/internal/setting"
	session "clara/internal/store/code"
)

type Host struct {
	Config     setting.Config
	Models     func(context.Context, string) (modelapi.LanguageModel, error)
	now        func() time.Time
	listModels bool
}

type Conversation struct {
	TerminalManager *toolapi.TerminalManager
	Host            Host
	Workspace       Workspace
	Store           *session.Store
	Session         *core.Session
	sessionMu       sync.RWMutex
	startMu         sync.Mutex
	lifetime        context.Context
	suggestion      *suggestionTurn
	stopSuggestion  context.CancelFunc
	suggestionJobs  sync.WaitGroup
	refreshed       atomic.Pointer[setting.Config]

	model      modelapi.LanguageModel
	plan       *toolapi.MemoryPlan
	items      []modelapi.AgentTool
	mcp        *mcp.Manager
	tasks      *toolapi.TaskScope
	backend    toolapi.TaskBackend
	external   *toolapi.ACPTaskBackend
	cancel     context.CancelFunc
	activities *activityLog
	compacting atomic.Bool
	joining    atomic.Bool
	retrying   atomic.Pointer[session.RetryStatus]
}

func (h Host) Open(ctx context.Context, workspace Workspace, store *session.Store, extra []mcp.ServerConfig) (*Conversation, error) {
	return h.open(ctx, workspace, store, extra, nil)
}

func (h Host) OpenWithMCPProgress(ctx context.Context, workspace Workspace, store *session.Store, report func(mcp.StartupProgress)) (*Conversation, error) {
	return h.open(ctx, workspace, store, nil, report)
}

func (h Host) toolLimits(store *session.Store) core.ToolLimits {
	cfg := h.Config.Tools
	return core.ToolLimits{Timeout: time.Duration(cfg.DefaultTimeoutSeconds) * time.Second,
		Parallel: cfg.Parallel, TaskWait: time.Duration(cfg.TaskWaitSeconds) * time.Second,
		OutputBytes: cfg.OutputBytes, Store: store, WebQueryRunes: cfg.WebSearch.QueryRunes, WebResults: cfg.WebSearch.Results}
}

func (h Host) open(ctx context.Context, workspace Workspace, store *session.Store, extra []mcp.ServerConfig, report func(mcp.StartupProgress)) (*Conversation, error) {
	meta := store.Meta()
	h.Config.Options.DeferCloud = true
	reloaded, err := h.Config.Reload(ctx, workspace.Cwd, workspace.Root)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	h.Config, err = reloaded.ForSession(ctx, sessionView(meta).Selection, h.listModels)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	if h.listModels && h.Models == nil && h.Config.NeedsSetup() {
		return nil, errors.Join(setting.ErrCloudLogin, store.Close())
	}
	if meta.ID == "" {
		if err := store.SetRuntimeMode(h.Config.RuntimeMode); err != nil {
			return nil, errors.Join(err, store.Close())
		}
	}
	if meta.ID == "" && (h.Config.DefaultModel != "" || h.Config.Options.Reload) {
		profile, available := h.Config.Models[h.Config.DefaultModel]
		if !available && h.Config.UsingCloud() {
			profile.Effort = h.Config.ReasoningEffort
		}
		store.SetInitialModel(h.Config.DefaultModel, string(profile.Effort))
		meta = store.Meta()
	}
	if meta.ID == "" || meta.Provider == "" {
		planEffort := meta.PlanEffort
		if planEffort == "" {
			planEffort = string(h.Config.PlanEffort)
		}
		sel := sessionView(meta).Selection
		sel.Provider, sel.Cloud = h.Config.ModelProvider, h.Config.UsingCloud()
		sel.PlanEffort, sel.PlanModelDefault = planEffort, h.Config.CloudPlanDefault
		store.SetPendingSelection(sel)
	} else if meta.Cloud && h.Config.UsingCloud() && meta.Provider != h.Config.ModelProvider {
		sel := sessionView(meta).Selection
		sel.Provider = h.Config.ModelProvider
		store.SetPendingSelection(sel)
	}
	ctx = core.WithToolLimits(ctx, h.toolLimits(store))
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	c := &Conversation{Host: h, Workspace: workspace, Store: store,
		plan: &toolapi.MemoryPlan{}, lifetime: lifetime, cancel: cancel}
	cleanup := func(err error) (*Conversation, error) {
		return nil, errors.Join(err, c.Close())
	}
	model, err := c.resolveModel(ctx, &h.Config)
	c.Host = h
	if err != nil {
		return cleanup(err)
	}
	c.model = model
	c.TerminalManager = toolapi.NewTerminalManager(toolapi.LocalTerminals(workspace.Cwd), store.SaveTerminals)
	if err := c.TerminalManager.Restore(store.TerminalState()); err != nil {
		return cleanup(err)
	}
	files := workspace.files()
	files.ImageOptions = imageOptions(h.Config.Images.Defaults())
	c.items = append(hostPathTools(files.All()), c.shellTool(workspace),
		toolapi.GetPlan(c.plan), toolapi.UpdatePlan(c.plan))
	c.items = append(c.items, c.TerminalManager.Tools()...)
	c.items = append(c.items, c.messageSearch(), c.messageRead(), toolapi.ReadOutput())
	webSearch, err := h.Config.WebSearchProvider()
	if err != nil {
		return cleanup(err)
	}
	c.items = append(c.items, toolapi.NewSearch(webSearch).Tools(h.Config.Tools.WebSearch.FetchEnabled)...)
	c.items = append(c.items, toolapi.QuestionTools()...)
	if len(h.Config.MCP)+len(extra) > 0 {
		names := make([]string, 0, len(h.Config.MCP))
		for name := range h.Config.MCP {
			names = append(names, name)
		}
		slices.Sort(names)
		configs := make([]mcp.ServerConfig, 0, len(names)+len(extra))
		for _, name := range names {
			if setting.Enabled(h.Config.MCP[name].Enabled) {
				configs = append(configs, h.Config.MCP[name].Server(name, workspace.Cwd))
			}
		}
		configs = append(configs, extra...)
		c.mcp, err = mcp.ConnectWithProgress(ctx, configs, report)
		if err != nil {
			return cleanup(err)
		}
	}
	manager := toolapi.NewTaskManager(c.buildTask, h.Config.Tools.TaskConcurrency, 3)
	allowed := make([]string, 0, len(c.items)+8)
	for _, tool := range append(slices.Clone(c.items), taskTools(&toolapi.TaskScope{}, true)...) {
		allowed = append(allowed, tool.Info().Name)
	}
	allowed = append(allowed, "read_skill", "read_skill_resource")
	taskHistory := func() []modelapi.Message {
		c.sessionMu.RLock()
		defer c.sessionMu.RUnlock()
		return c.Session.Messages()
	}
	var remoteTools func(modelapi.LanguageModel) []toolapi.Tool
	if c.mcp != nil {
		remoteTools = func(language modelapi.LanguageModel) []toolapi.Tool {
			return c.configureTools(c.mcp.Tools(), profileOf(language))
		}
	}
	c.tasks = manager.Scope(lifetime, "", toolapi.ScopeOptions{
		AllowedTools:  allowed,
		MCPTools:      remoteTools,
		ResolveSource: c.taskSource,
		OnJoin:        c.joining.Store,
		History:       taskHistory,
		Event:         c.recordTask,
		Usage: func(ctx context.Context, usage modelapi.Usage) error {
			c.sessionMu.RLock()
			defer c.sessionMu.RUnlock()
			return c.Session.Emit(ctx, "task.usage", modelapi.Response{Usage: usage})
		},
		Publish: func(ctx context.Context, info toolapi.TaskInfo) error {
			c.sessionMu.RLock()
			defer c.sessionMu.RUnlock()
			return c.Session.Emit(ctx, "task.updated", info)
		},
	})
	var backend toolapi.TaskBackend = c.tasks
	if len(h.Config.ACP) > 0 {
		configs := make(map[string]core.ACPExternalConfig, len(h.Config.ACP))
		executable, err := os.Executable()
		if err != nil {
			return cleanup(err)
		}
		for name, config := range h.Config.ACP {
			if config.Command == "" || name == "" {
				return cleanup(errors.New("external ACP agent needs a name and command"))
			}
			args := append([]string{"__acp_exec", config.Command}, config.Args...)
			configs[name] = core.ACPExternalConfig{Command: executable, Args: args, Cwd: workspace.Cwd, Env: config.Env}
		}
		c.external = toolapi.NewACPTaskBackend(configs, h.Config.Tools.TaskConcurrency)
		c.external.ResolveSource = c.taskSource
		c.external.History = taskHistory
		c.external.Event = func(ctx context.Context, e toolapi.TaskEvent) error {
			e.RuntimeMode = c.Store.Meta().RuntimeMode
			return c.recordTask(ctx, e)
		}
		backend = &taskRouter{local: c.tasks, external: c.external}
	}
	c.backend = backend
	c.activities = newActivityLog(func() string {
		if active := c.Session.Active(); active != nil {
			return active.ID
		}
		return ""
	}, func(activity session.ToolActivity) error {
		return c.publishActivity(activity)
	})
	c.activities.store = store
	c.items = append(c.items, taskTools(backend, true)...)
	if c.external != nil {
		c.items = append(c.items, toolapi.ListACPSessions(c.external))
	}
	engine := core.NewAgent(model)
	if meta.ID == "" {
		c.Session, err = core.NewSession(ctx, engine, store)
	} else {
		c.Session, err = core.OpenSession(ctx, engine, store, meta.ID)
	}
	if err != nil {
		return cleanup(err)
	}
	if meta.ID == "" {
		if err := c.SetPlanMode(setting.Enabled(h.Config.DefaultPlanMode)); err != nil {
			return cleanup(err)
		}
	}
	if err := store.InterruptCommands(); err != nil {
		return cleanup(err)
	}
	if err := store.MarkHostPaths(); err != nil {
		return cleanup(err)
	}
	if active := store.ActiveTurn(); active != nil {
		mode := prompt.Execute
		if active.Planning {
			mode = prompt.Plan
		}
		if _, err := c.Session.ResumeScript(lifetime, c.Call(mode, false)); err != nil {
			return cleanup(err)
		}
	}
	return c, nil
}

func (h Host) model(ctx context.Context, name, effort string) (modelapi.LanguageModel, error) {
	profile, ok := h.Config.Models[name]
	if !ok {
		return nil, fmt.Errorf("model %q is not configured", name)
	}
	level := modelapi.ReasoningEffort(effort)
	if !setting.ValidEffort(level) {
		return nil, errors.New("invalid reasoning effort")
	}
	if !profile.Allows(level) {
		return nil, errors.New("reasoning effort is not supported by this model")
	}
	factory := h.Models
	if factory == nil {
		var err error
		h.Config.DefaultModel = name
		factory, err = h.Config.Factory()
		if err != nil {
			return nil, err
		}
	}
	model, err := factory(ctx, profile.ID)
	if err != nil {
		return nil, err
	}
	model = diagnosticModel{LanguageModel: model, redact: h.Config.Redact}
	if level != "" {
		model = effortModel{LanguageModel: model, effort: level}
	}
	return capabilityModel{LanguageModel: model, profile: profile}, nil
}

func (c *Conversation) recordTask(ctx context.Context, e toolapi.TaskEvent) error {
	c.sessionMu.RLock()
	defer c.sessionMu.RUnlock()
	e.Text = c.Host.Config.Redact(e.Text)
	if e.Change != nil {
		e.Change.Diff = c.Host.Config.Redact(e.Change.Diff)
	}
	if err := c.Store.RecordTask(ctx, e); err != nil {
		return err
	}
	summary, ok := e.Summary()
	if !ok {
		return nil
	}
	return c.Session.CheckpointEvent(ctx, "team", summary)
}

type effortModel struct {
	modelapi.LanguageModel
	effort modelapi.ReasoningEffort
}

func (m effortModel) Generate(ctx context.Context, call modelapi.Call) (*modelapi.Response, error) {
	if call.ProviderOptions.ReasoningEffort == nil {
		call.ProviderOptions.ReasoningEffort = &m.effort
	}
	return m.LanguageModel.Generate(ctx, call)
}

func (m effortModel) Stream(ctx context.Context, call modelapi.Call) (modelapi.StreamResponse, error) {
	if call.ProviderOptions.ReasoningEffort == nil {
		call.ProviderOptions.ReasoningEffort = &m.effort
	}
	return m.LanguageModel.Stream(ctx, call)
}

func (c *Conversation) ChangeModel(ctx context.Context, name, effort string) error {
	return c.ChangeSelection(ctx, c.CurrentConfig().ModelProvider, name, effort, prompt.Execute)
}

func (c *Conversation) Call(mode prompt.Mode, review bool) core.AgentStreamCall {
	return c.call(mode, review, nil)
}

func retryLimit(connection setting.Provider) int {
	if connection.RequestMaxRetries != nil {
		return *connection.RequestMaxRetries
	}
	return core.DefaultRetryOptions().MaxRetries
}

func (c *Conversation) reportRetry(ctx context.Context, attempt, limit int, err *core.ProviderError, delay time.Duration) {
	if attempt == 0 {
		c.retrying.Store(nil)
		return
	}
	failure := session.Failure{Kind: "connection", Message: "Connection interrupted"}
	if err != nil {
		failure = session.DescribeFailure(err)
	}
	failure.Message = c.Host.Config.Redact(failure.Message)
	status := session.RetryStatus{Attempt: attempt, Limit: limit, DelayMS: delay.Milliseconds(), Kind: failure.Kind, Message: failure.Message}
	c.retrying.Store(&status)
	_ = c.Session.Emit(ctx, "model.retry", status)
}

func (c *Conversation) turnTools(tracked *planRun, runtime *toolapi.Runtime) ([]modelapi.AgentTool, *toolapi.MemoryPlan) {
	items := c.items
	checklist := c.plan
	if tracked != nil {
		read, update := c.trackedPlanTools(tracked.Plan.ID)
		items = slices.Clone(items)
		for i, item := range items {
			switch item.Info().Name {
			case "get_plan":
				items[i] = read
			case "update_plan":
				items[i] = update
			}
		}
		checklist = nil
	}
	if runtime.Mode == core.Persistent && !runtime.Planning {
		items = append(slices.Clone(items), runtime.Sleep())
	}
	return items, checklist
}

func (c *Conversation) call(mode prompt.Mode, review bool, tracked *planRun) core.AgentStreamCall {
	role := ""
	if review {
		mode, role = prompt.Plan, "reviewer"
	}
	var compaction session.Compaction
	runtime := c.turnRuntime(mode, review, tracked)
	language := c.model
	meta := c.Store.Meta()
	if core.UsesHighestEffort(meta.RuntimeMode) || mode == prompt.Plan && meta.PlanModelDefault {
		if m, ok := language.(capabilityModel); ok {
			if wrapped, ok := m.LanguageModel.(effortModel); ok {
				m.LanguageModel = wrapped.LanguageModel
				language = m
			}
		}
	}
	items, checklist := c.turnTools(tracked, runtime)
	options := preparation{runtime: runtime, compaction: &compaction, tracked: tracked}
	call := core.AgentStreamCall{
		CodeMode:     &core.CodeMode{Subagents: c.tasks, Recover: toolapi.SubagentRecovery(c.Store.SubagentReceipt)},
		CaptureInput: c.captureInput(mode, role, language, items, true, options),
		PrepareStep:  c.prepare(mode, role, language, items, checklist, true, options),
	}
	retries := retryLimit(c.CurrentConfig().Connection())
	call.MaxRetries = new(retries)
	runtime.Bind(&call)
	if runtime.Mode == core.Persistent && !runtime.Planning {
		call.RestUntil = func() time.Time {
			wake := runtime.State.WakeAt
			runtime.State.WakeAt = 0
			return time.UnixMilli(wake)
		}
	}
	effort := modelapi.ReasoningEffort(c.ModeEffort(mode))
	if effort != "" {
		call.ProviderOptions.ReasoningEffort = &effort
	}
	attempt := 0
	responseStarted := false
	call.OnStepStart = func(step int) error {
		if runtime.State.Phase == "waiting" && runtime.State.WakeAt == 0 {
			runtime.State.Phase, runtime.State.Detail = "running", ""
			if err := c.Session.CheckpointEvent(context.Background(), "runtime", toolapi.RuntimeState{Phase: "running", Round: runtime.State.Round}); err != nil {
				return err
			}
		}
		attempt = 0
		c.retrying.Store(nil)
		responseStarted = false
		return c.Session.Emit(context.Background(), "model.started", map[string]int{"step": step})
	}
	call.OnChunk = func(part modelapi.StreamPart) error {
		if !responseStarted && part.Type != modelapi.StreamPartTypeWarnings && part.Type != modelapi.StreamPartTypeError {
			c.retrying.Store(nil)
			responseStarted = true
			if err := c.Session.Emit(context.Background(), "model.responding", nil); err != nil {
				return err
			}
		}
		switch part.Type {
		case modelapi.StreamPartTypeTextDelta, modelapi.StreamPartTypeFinish, modelapi.StreamPartTypeReasoningDelta:
			c.Store.ObserveReply(part)
		case modelapi.StreamPartTypeReasoningStart, modelapi.StreamPartTypeReasoningEnd:
			c.Store.ObserveReply(part)
			fallthrough
		case modelapi.StreamPartTypeTextStart, modelapi.StreamPartTypeTextEnd:
			return c.Session.Emit(context.Background(), string(part.Type), part)
		}
		return nil
	}
	call.OnStreamReset = func() error {
		c.Store.ResetReply()
		responseStarted = false
		return nil
	}
	call.OnRetry = func(err *core.ProviderError, delay time.Duration) {
		attempt++
		c.reportRetry(context.Background(), attempt, retries, err, delay)
	}
	call.OnToolCall = c.activities.start
	call.OnToolOutput = c.activities.output
	call.OnError = func(err error) {
		c.retrying.Store(nil)
		if runtime.Mode != "" {
			c.tasks.CancelRunning()
		}
		c.activities.finish(err)
		failure := session.DescribeFailure(err)
		if responseStarted && failure.Kind == "connection" {
			failure.Kind = "stream"
		}
		failure.Message = c.Host.Config.Redact(failure.Message)
		_ = c.Session.Emit(context.Background(), "model.error", failure)
	}
	call.OnAgentFinish = func(*core.AgentResult) error {
		c.activities.finish(nil)
		return nil
	}
	call.OnHistory = func([]modelapi.Message) error {
		return c.Session.Emit(context.Background(), session.ContextCompactedKind, compaction)
	}
	if review {
		call.AuthorizeTool = toolapi.PlanOnly
	} else if mode == prompt.Plan {
		call.AuthorizeTool = toolapi.PlanExploration
	} else if tracked != nil {
		call.FollowUp = func() []modelapi.Message {
			state, _, ok := c.Store.TrackedPlan(tracked.Plan.ID)
			if !ok || state.Status != session.PlanActive {
				return nil
			}
			return []modelapi.Message{continuePlan("Continue the approved plan until its acceptance criteria are met or a concrete blocker prevents progress.")}
		}
	}
	call.OnToolResult = func(result modelapi.ToolResultContent) error {
		if err := c.activities.complete(result); err != nil {
			return err
		}
		switch result.ToolName {
		case "update_plan":
			if _, failed := modelapi.AsToolResultOutputType[modelapi.ToolResultOutputContentError](result.Result); failed {
				return nil
			}
			var plan toolapi.PlanState
			if tracked != nil {
				_, plan, _ = c.Store.TrackedPlan(tracked.Plan.ID)
			} else {
				var err error
				plan, err = c.plan.GetPlan(context.Background())
				if err != nil {
					return err
				}
			}
			return c.Session.Emit(context.Background(), session.ChecklistKind, plan)
		}
		return nil
	}
	toolapi.BindQuestions(&call)
	return call
}

func (c *Conversation) Start(ctx context.Context, mode prompt.Mode, text string, review bool) (*core.Run, error) {
	return c.StartWithAttachments(ctx, mode, text, review, nil)
}

func (c *Conversation) StartWithAttachments(ctx context.Context, mode prompt.Mode, text string, review bool, saved []session.Attachment) (*core.Run, error) {
	return c.start(ctx, mode, text, review, saved, nil)
}

func (c *Conversation) StartQueued(ctx context.Context, mode prompt.Mode, queued []core.QueuedInput) (*core.Run, error) {
	return c.start(ctx, mode, "", false, nil, queued)
}

func (c *Conversation) start(ctx context.Context, mode prompt.Mode, text string, review bool, saved []session.Attachment, queued []core.QueuedInput) (*core.Run, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	if err := c.ensureModel(ctx); err != nil {
		return nil, err
	}
	files, err := c.prepareAttachments(ctx, saved)
	if err != nil {
		return nil, err
	}
	if err := c.compactRunHistory(ctx, mode); err != nil {
		return nil, err
	}
	if review && !c.Workspace.Git {
		return nil, errors.New("/review requires a Git working tree")
	}
	call := c.Call(mode, review)
	if mode == prompt.Plan && !review {
		ctx = session.WithPlanning(ctx)
	}
	call.Prompt = text
	call.Files = files
	for _, input := range queued {
		call.Messages = append(call.Messages, input.Message)
	}
	return c.startRun(ctx, call, true)
}

func (c *Conversation) compactRunHistory(ctx context.Context, mode prompt.Mode) error {
	if session.MediaBytes(c.Session.Messages()) > 16<<20 {
		return c.compact(ctx, mode)
	}
	return nil
}

type preparation struct {
	workspace  *Workspace
	runtime    *toolapi.Runtime
	inspect    bool
	preview    *prompt.Window
	compact    bool
	compaction *session.Compaction
	task       *toolapi.TaskScope
	assignment *prompt.Fragment
	tracked    *planRun
}

func (c *Conversation) prepare(inputMode prompt.Mode, role string, model modelapi.LanguageModel, registered []modelapi.AgentTool, plan *toolapi.MemoryPlan, foreground bool, options preparation) core.PrepareStepFunction {
	base := prompt.Base(prompt.Config{Subagent: !foreground, Role: role})
	var background prompt.BackgroundSummary
	return func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		ctx = core.WithToolLimits(ctx, c.Host.toolLimits(c.Store))
		mode := inputMode
		if foreground {
			ctx = toolapi.WithPlanMode(ctx, mode == prompt.Plan && role != "reviewer")
		} else if toolapi.InPlanMode(ctx) {
			mode = prompt.Plan
		}
		readOnly := readOnlyRole(role) && !toolapi.InPlanMode(ctx)
		if options.compaction != nil {
			*options.compaction = session.Compaction{}
		}
		history := step.Messages
		window, err := prompt.LoadWindow(step.ContextState)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		window = migrateEnvironmentWindow(window)
		inputs, err := decodeInputSnapshots(step.Inputs)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		profile := profileOf(model)
		workspace := options.workdir(c)
		items := c.requestTools(ctx, registered, foreground, readOnly, profile, options)
		policy := c.requestPolicy(mode, role, items, foreground, readOnly, options)
		var previous []prompt.Fragment
		if len(inputs) > 0 {
			if !foreground && window.Version == 0 {
				// A child owns its initial role and policy even before copied history.
				inputs[0].At = 0
			}
			previous = inputs[len(inputs)-1].Fragments
		} else if window.Matches(history) && (step.StepNumber != 0 || step.RecoverContext || options.compact || options.inspect && c.Store.ActiveTurn() != nil) {
			previous = window.Snapshot
		}
		var fragments []prompt.Fragment
		if previous == nil || !foreground && window.Version != 0 && policy.workspaceChanged(window.Snapshot, workspace) {
			fragments, err = c.inputFragments(ctx, policy, options)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
		} else {
			fragments = policy.refresh(previous)
		}
		if len(inputs) > 0 {
			// Earlier queued inputs retain the policy and mode active at submission.
			inputs[len(inputs)-1].Fragments = slices.Clone(fragments)
		}
		fragments = append(fragments, workspace.environment(readOnly, policy.has)...)
		state := prompt.Context{}
		if plan != nil {
			list, err := plan.GetPlan(ctx)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			if len(list.Steps) > 0 {
				state.Plan = jsonText(list)
			}
		}
		if tracked := options.tracked; tracked != nil {
			if plan, checklist, ok := c.Store.TrackedPlan(tracked.Plan.ID); ok {
				state.Plan = jsonText(planContext(plan, checklist))
			}
		}
		if foreground && !readOnly {
			if tasks, err := c.backend.List(ctx); err == nil && len(tasks) > 0 {
				tasks = slices.DeleteFunc(tasks, func(task toolapi.TaskInfo) bool { return task.Archived })
				for i := range tasks {
					tasks[i].Result, tasks[i].Structured = "", nil
				}
				if len(tasks) > 0 {
					state.Tasks = jsonText(tasks)
				}
			}
		}
		for _, item := range []struct{ kind, text string }{{"plan", state.Plan}, {"tasks", state.Tasks}} {
			fragments = append(fragments, prompt.Fragment{Kind: item.kind, Source: "host", Lifecycle: "step", Role: modelapi.MessageRoleUser, Text: item.text})
		}
		if policy.has["clara__terminal__list"] {
			if terminals := c.terminalSummaries(ctx); len(terminals) > 0 {
				fragments = append(fragments, prompt.Fragment{Kind: "background_terminals", Source: "current session", Lifecycle: "step", Role: modelapi.MessageRoleUser, Text: jsonText(terminals)})
			}
		}
		if options.inspect {
			fragments = options.runtime.WithClock(fragments)
		} else {
			fragments = options.runtime.PrepareStep(fragments, history, previous, step.RecoverContext)
		}
		fragments = options.withApprovedPlan(history, fragments)
		compactor := c.compactor(profile)
		request, nextWindow, err := window.PrepareInputs(history, fragments, base, inputs)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if options.inspect {
			if options.preview != nil {
				*options.preview = nextWindow
			}
			if compactor.Project != nil {
				request = compactor.Project(request)
			}
			return ctx, core.PrepareStepResult{Model: model, Tools: items, Messages: request}, nil
		}
		compactor.Force = options.compact || step.RecoverContext
		if pending := prompt.PendingInputCount(step); pending > 0 {
			compactor.PendingFrom = new(len(history) - pending)
		}
		if foreground {
			compactor.OnCompaction = func(active bool) {
				c.compacting.Store(active)
				if !active {
					c.retrying.Store(nil)
				}
			}
			compactor.OnRetry = func(ctx context.Context, attempt int, cause *core.ProviderError, delay time.Duration) {
				c.reportRetry(ctx, attempt, *compactor.MaxRetries, cause, delay)
			}
		} else {
			compactor.OnCompaction = options.task.ReportCompaction
		}
		compactor.Transcript = nextWindow.Prefix
		compactor.Assemble = nextWindow.Prefix
		var compactedWindow prompt.Window
		compactor.AssembleCompacted = func(messages []modelapi.Message, anchors []int) ([]modelapi.Message, error) {
			mapped, err := nextWindow.Remap(messages, anchors)
			if err != nil {
				return nil, err
			}
			current := options.withApprovedPlan(messages, mapped.Snapshot)
			var assembled []modelapi.Message
			assembled, compactedWindow, err = mapped.Prepare(messages, current)
			return assembled, err
		}
		definitions := options.task.PromptDefinitions(items)
		compactor.Definitions = definitions
		config := c.CurrentConfig()
		connection := config.Connection()
		wireAPI := connection.WireAPI
		if config.UsingCloud() {
			wireAPI += " " + connection.BaseURL
		}
		signature, err := requestSignature(model, wireAPI, profile.Images(), base, definitions)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		observe := func() ([]modelapi.Message, prompt.PrefixReport) {
			projected := request
			if compactor.Project != nil {
				projected = compactor.Project(request)
			}
			return projected, nextWindow.Observe(projected, definitions, signature)
		}
		if !options.compact {
			meta := c.Store.Meta()
			compactor.Background = prompt.SessionBackground(step, &background)
			compactor.Scope = prompt.SummaryScope{Conversation: meta.ID, Branch: meta.ID, Source: signature}
			if options.assignment != nil {
				compactor.Scope.Branch = cmp.Or(options.assignment.Scope, meta.ID)
			}
			compactor.RestoreSummary(window)
			// A child can have a different history even when the model matches.
			if !foreground {
				meta = session.Meta{}
			}
			projected, report := observe()
			tokens, err := activeContextTokens(step, meta, window, report, projected, definitions)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			compactor.ActiveContextTokens = &tokens
		}
		started := time.Now()
		result, err := compactor.FitStep(ctx, model, base, history, items)
		compacted := result.History
		elapsed := time.Since(started)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if compacted != nil {
			request, nextWindow, err = compactedWindow.PrepareWithBase(compacted, compactedWindow.Snapshot, base)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			projected, _ := observe()
			estimate, err := prompt.Measure("", projected, definitions)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			nextWindow.CompactedTokens = new(estimate.Tokens)
		}
		nextWindow.RequestSignature = signature
		checkpoint, err := compactor.Checkpoint(nextWindow)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if compacted != nil && options.compaction != nil {
			options.compaction.DurationMS = new(elapsed.Milliseconds())
		}
		result.Model, result.Tools, result.Messages = model, items, request
		result.ContextState, result.RecordUsage = checkpoint, compactor.UsageRecorder(nextWindow)
		return ctx, result, nil
	}
}

func jsonText(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func (c *Conversation) Skills(ctx context.Context) ([]Skill, error) {
	skills, _, err := c.Workspace.skills(ctx, c.Host.Config.Home)
	return skills, err
}

func (c *Conversation) MCPStatuses() []mcp.Status {
	if c.mcp == nil {
		return nil
	}
	return c.mcp.Statuses()
}

func (c *Conversation) Compact(ctx context.Context, modes ...prompt.Mode) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	if err := c.ensureModel(ctx); err != nil {
		return err
	}
	return c.compact(ctx, modes...)
}

func (c *Conversation) compact(ctx context.Context, modes ...prompt.Mode) error {
	old := c.Session
	if old.Active() != nil {
		return errors.New("finish or cancel the current turn before compacting")
	}
	history, window, inputs := old.PromptSnapshotWithInputs()
	if len(history) == 0 {
		return errors.New("there is no conversation to compact")
	}
	mode := prompt.Execute
	if len(modes) > 0 {
		mode = modes[0]
	}
	var compaction session.Compaction
	prepare := c.prepare(mode, "", c.model, c.items, c.plan, true, preparation{compact: true, compaction: &compaction})
	_, result, err := prepare(ctx, core.PrepareStepFunctionOptions{Messages: history, ContextState: window, Inputs: inputs})
	if err != nil {
		return err
	}
	if result.History == nil {
		return errors.New("there is no completed history to compact")
	}
	if err := c.Store.ReplaceHistory(ctx, result.History, result.ContextState, compaction); err != nil {
		return err
	}
	next, err := core.OpenSession(context.WithoutCancel(ctx), core.NewAgent(c.model), c.Store, old.ID())
	if err != nil {
		return err
	}
	c.sessionMu.Lock()
	c.Session = next
	c.sessionMu.Unlock()
	return old.Close(context.WithoutCancel(ctx))
}

func (c *Conversation) Close() error {
	c.cancel()
	c.CancelSuggestion()
	c.suggestionJobs.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var err error
	if c.Session != nil {
		err = errors.Join(err, c.Session.Close(ctx))
	}
	if c.tasks != nil {
		err = errors.Join(err, c.tasks.Close(ctx))
	}
	if c.external != nil {
		tasks, listErr := c.external.List(ctx)
		err = errors.Join(err, listErr)
		for _, task := range tasks {
			err = errors.Join(err, c.external.CloseTask(ctx, task.ID))
		}
	}
	if c.TerminalManager != nil {
		err = errors.Join(err, c.TerminalManager.Close())
	}
	return errors.Join(err, c.mcp.Close(), c.Store.Close())
}

func (c *Conversation) QueueInput(ctx context.Context, run *core.Run, text string, follow bool) (bool, error) {
	return c.QueueAttachments(ctx, run, text, follow, nil)
}

func (c *Conversation) PrepareInput(ctx context.Context, text string, saved []session.Attachment) (modelapi.Message, error) {
	files, err := c.prepareAttachments(ctx, saved)
	if err != nil {
		return modelapi.Message{}, err
	}
	if err := ctx.Err(); err != nil {
		return modelapi.Message{}, err
	}
	return modelapi.NewUserMessage(text, files...), nil
}

func (c *Conversation) QueueAttachments(ctx context.Context, run *core.Run, text string, follow bool, saved []session.Attachment) (bool, error) {
	input, err := c.PrepareInput(ctx, text, saved)
	if err != nil {
		return false, err
	}
	if follow {
		err = run.FollowUp(input)
	} else {
		err = run.Steer(input)
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
