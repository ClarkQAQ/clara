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

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/coding/code/tools/channels"
	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/contextops"
	"clara/pkg/tool/mcp"
	plantool "clara/pkg/tool/plan"
	"clara/pkg/tool/question"
	runtool "clara/pkg/tool/run"
	sessiontool "clara/pkg/tool/session"
	"clara/pkg/tool/subagent"
	"clara/pkg/tool/terminal"
	"github.com/samber/do/v2"
)

type Host struct {
	temporarySession bool
	Config           setting.Config
	Models           func(context.Context, string) (modelapi.LanguageModel, error)
	now              func() time.Time
	listModels       bool
}

type Conversation struct {
	deliveryDone    chan struct{}
	TerminalManager *terminal.Manager
	Host            Host           `do:""`
	Workspace       Workspace      `do:""`
	Store           *session.Store `do:""`
	Session         *core.Session
	sessionMu       sync.RWMutex
	startMu         sync.Mutex
	lifetime        context.Context
	suggestion      *suggestionTurn
	stopSuggestion  context.CancelFunc
	suggestionJobs  sync.WaitGroup
	refreshed       atomic.Pointer[setting.Config]
	channels        atomic.Pointer[channels.Catalog]
	channelServers  []string

	model      modelapi.LanguageModel
	plan       *plantool.Memory
	items      []modelapi.AgentTool
	mcp        *mcp.Manager
	tasks      *subagent.Scope
	backend    subagent.Backend
	external   *subagent.ACPBackend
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
	return core.ToolLimits{Timeout: time.Duration(cfg.DefaultTimeoutSeconds) * time.Second, PersistTimeout: h.Config.Timeouts.SessionWrite(),
		Parallel:    cfg.Parallel,
		OutputBytes: cfg.OutputBytes, Store: store, WebQueryRunes: cfg.WebSearch.QueryRunes, WebResults: cfg.WebSearch.Results}
}

func (h Host) open(ctx context.Context, workspace Workspace, store *session.Store, extra []mcp.ServerConfig, report func(mcp.StartupProgress)) (*Conversation, error) {
	i := do.New()
	do.ProvideValue(i, workspace)
	do.ProvideValue(i, store)
	do.Provide(i, func(i do.Injector) (Host, error) {
		return h.sessionHost(ctx, do.MustInvoke[Workspace](i), do.MustInvoke[*session.Store](i))
	})
	c, err := do.InvokeStruct[*Conversation](i)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	ctx = core.WithToolLimits(ctx, c.Host.toolLimits(store))
	c.lifetime, c.cancel = context.WithCancel(context.WithoutCancel(ctx))
	c.plan = new(plantool.Memory)
	if err := c.openServices(ctx, i, extra, report); err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return c, nil
}

func (h Host) sessionHost(ctx context.Context, workspace Workspace, store *session.Store) (Host, error) {
	meta := store.Meta()
	h.Config.Options.DeferCloud = true
	reloaded, err := h.Config.Reload(ctx, workspace.Cwd, workspace.Root)
	if err != nil {
		return Host{}, err
	}
	h.Config, err = reloaded.ForSession(ctx, meta.Selection(), h.listModels)
	if err != nil {
		return Host{}, err
	}
	if meta.ID == "" && h.listModels && h.Models == nil && h.Config.NeedsSetup() {
		return Host{}, setting.ErrCloudLogin
	}
	if meta.ID == "" {
		if err := store.SetRuntimeMode(h.Config.RuntimeMode); err != nil {
			return Host{}, err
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
		planEffort := cmp.Or(meta.PlanEffort, string(h.Config.PlanEffort))
		sel := meta.Selection()
		sel.Provider, sel.Cloud = h.Config.ModelProvider, h.Config.UsingCloud()
		sel.PlanEffort, sel.PlanModelDefault = planEffort, h.Config.CloudPlanDefault
		store.SetPendingSelection(sel)
	} else if meta.Cloud && h.Config.UsingCloud() && meta.Provider != h.Config.ModelProvider {
		sel := meta.Selection()
		sel.Provider = h.Config.ModelProvider
		store.SetPendingSelection(sel)
	}
	return h, nil
}

// Each conversation owns its services, including sessions opened by the same ACP client.
func (c *Conversation) openServices(ctx context.Context, i do.Injector, extra []mcp.ServerConfig, report func(mcp.StartupProgress)) error {
	store, workspace := c.Store, c.Workspace
	id := store.Meta().ID
	c.registerServices(ctx, i, id, extra, report)
	var err error
	c.model, err = do.Invoke[modelapi.LanguageModel](i)
	if err != nil {
		return err
	}
	c.TerminalManager, err = do.Invoke[*terminal.Manager](i)
	if err != nil {
		return err
	}
	if err := c.TerminalManager.Restore(store.TerminalState()); err != nil {
		return err
	}
	files := workspace.files()
	files.ImageOptions = imageOptions(c.ImageLimits())
	c.items = append(hostPathTools(files.All()), c.shellTool(workspace),
		plantool.Get(c.plan), plantool.UpdateTool(c.plan))
	c.items = append(c.items, c.TerminalManager.Tools()...)
	c.items = append(c.items, c.messageSearch(), c.messageRead(), c.modelList())
	c.items = append(c.items, contextops.RewriteTools(rewriteWorkingContext)...)
	for _, server := range extra {
		c.channelServers = append(c.channelServers, server.Name)
	}

	catalog, err := do.Invoke[*channels.Catalog](i)
	if err != nil {
		return err
	}
	c.channels.Store(catalog)
	c.items = append(c.items, question.Tools()...)
	c.items = append(c.items, sessiontool.Tools(sessiontool.Code, c.sessionTool)...)
	c.mcp, err = do.Invoke[*mcp.Manager](i)
	if err != nil {
		return err
	}
	c.tasks, err = do.Invoke[*subagent.Scope](i)
	if err != nil {
		return err
	}
	c.external, err = do.Invoke[*subagent.ACPBackend](i)
	if err != nil {
		return err
	}
	c.backend, err = do.Invoke[subagent.Backend](i)
	if err != nil {
		return err
	}
	c.activities = newActivityLog(func() string {
		if active := c.Session.Active(); active != nil {
			return active.ID
		}
		return ""
	}, func(activity session.ToolActivity) error {
		return c.publishActivity(activity)
	})
	c.activities.store = store

	c.items = append(c.items, taskTools(c.backend, true)...)
	c.Session, err = do.Invoke[*core.Session](i)
	if err != nil {
		return err
	}
	return c.restoreSession(id)
}

func (c *Conversation) registerServices(ctx context.Context, i do.Injector, id string, extra []mcp.ServerConfig, report func(mcp.StartupProgress)) {
	do.Provide(i, func(do.Injector) (modelapi.LanguageModel, error) {
		return c.resolveModel(ctx, &c.Host.Config)
	})
	do.Provide(i, func(i do.Injector) (core.Agent, error) {
		return core.NewAgent(do.MustInvoke[modelapi.LanguageModel](i)), nil
	})
	do.Provide(i, func(i do.Injector) (*core.Session, error) {
		engine, db := do.MustInvoke[core.Agent](i), do.MustInvoke[*session.Store](i)
		if id == "" {
			return core.NewSession(ctx, engine, db)
		}
		return core.OpenSession(ctx, engine, db, id)
	})
	do.Provide(i, func(i do.Injector) (*terminal.Manager, error) {
		return terminal.NewManager(terminal.Local(do.MustInvoke[Workspace](i).Cwd), do.MustInvoke[*session.Store](i).SaveTerminals), nil
	})
	do.Provide(i, func(do.Injector) (*channels.Catalog, error) {
		return channels.New(ctx, c.Host.Config, c.channelServers)
	})
	do.Provide(i, func(do.Injector) (*mcp.Manager, error) {
		return c.connectMCP(ctx, extra, report)
	})
	do.Provide(i, func(do.Injector) (*subagent.Manager, error) {
		return subagent.NewManager(c.buildTask, c.Host.Config.Tools.TaskConcurrency, 3), nil
	})
	do.Provide(i, func(i do.Injector) (*subagent.Scope, error) {
		return c.taskScope(do.MustInvoke[*subagent.Manager](i)), nil
	})
	do.Provide(i, func(do.Injector) (*subagent.ACPBackend, error) { return c.externalBackend() })
	do.Provide(i, func(i do.Injector) (subagent.Backend, error) {
		local := do.MustInvoke[*subagent.Scope](i)
		external := do.MustInvoke[*subagent.ACPBackend](i)
		if external == nil {
			return local, nil
		}
		return &taskRouter{local: local, external: external}, nil
	})
}

func (c *Conversation) restoreSession(id string) error {
	if id == "" {
		if err := c.SetPlanMode(setting.Enabled(c.Host.Config.DefaultPlanMode)); err != nil {
			return err
		}
	}
	if err := c.Store.InterruptCommands(); err != nil {
		return err
	}
	if err := c.Store.MarkHostPaths(); err != nil {
		return err
	}
	if active := c.Store.ActiveTurn(); active != nil {
		mode := prompt.Execute
		if active.Planning {
			mode = prompt.Plan
		}
		if _, err := c.Session.ResumeScript(c.lifetime, c.Call(mode)); err != nil {
			return err
		}
	}
	c.deliveryDone = make(chan struct{})
	go c.receiveSessionRequests()
	return nil
}

func (c *Conversation) connectMCP(ctx context.Context, extra []mcp.ServerConfig, report func(mcp.StartupProgress)) (*mcp.Manager, error) {
	config, cwd := c.Host.Config, c.Workspace.Cwd
	if len(config.MCP)+len(extra) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(config.MCP))
	for name := range config.MCP {
		names = append(names, name)
	}
	slices.Sort(names)
	configs := make([]mcp.ServerConfig, 0, len(names)+len(extra))
	for _, name := range names {
		if setting.Enabled(config.MCP[name].Enabled) {
			configs = append(configs, config.MCP[name].Server(name, cwd))
		}
	}
	configs = append(configs, extra...)
	for i := range configs {
		if configs[i].Timeout == 0 {
			configs[i].Timeout = config.Timeouts.HTTP()
		}
	}
	return mcp.ConnectWithProgress(ctx, configs, report)
}

func (c *Conversation) taskHistory() []modelapi.Message {
	c.sessionMu.RLock()
	defer c.sessionMu.RUnlock()
	return c.Session.Messages()
}

func (c *Conversation) taskScope(manager *subagent.Manager) *subagent.Scope {
	allowed := make([]string, 0, len(c.items)+8)
	for _, tool := range append(slices.Clone(c.items), taskTools(&subagent.Scope{}, true)...) {
		allowed = append(allowed, tool.Info().Name)
	}
	allowed = append(allowed, channels.Names()...)
	remoteTools := func(language modelapi.LanguageModel) []toolapi.Tool {
		return c.configureTools(c.channels.Load().MCP(c.mcp.Tools()), profileOf(language))
	}
	return manager.Scope(c.lifetime, "", subagent.ScopeOptions{
		AllowedTools:  allowed,
		MCPTools:      remoteTools,
		ResolveSource: c.taskSource,
		OnJoin:        c.joining.Store,
		History:       c.taskHistory,
		Event:         c.recordTask,
		Usage: func(ctx context.Context, usage modelapi.Usage) error {
			c.sessionMu.RLock()
			defer c.sessionMu.RUnlock()
			return c.Session.Emit(ctx, "task.usage", modelapi.Response{Usage: usage})
		},
		Publish: func(ctx context.Context, info subagent.Info) error {
			c.sessionMu.RLock()
			defer c.sessionMu.RUnlock()
			return c.Session.Emit(ctx, "task.updated", info)
		},
	})
}

func (c *Conversation) externalBackend() (*subagent.ACPBackend, error) {
	config, cwd := c.Host.Config, c.Workspace.Cwd
	if len(config.ACP) == 0 {
		return nil, nil
	}
	configs := make(map[string]core.ACPExternalConfig, len(config.ACP))
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	for name, entry := range config.ACP {
		if entry.Command == "" || name == "" {
			return nil, errors.New("external ACP agent needs a name and command")
		}
		args := append([]string{"__acp_exec", entry.Command}, entry.Args...)
		timeout := cmp.Or(entry.ConnectTimeoutSec, config.Tools.DefaultTimeoutSeconds)
		configs[name] = core.ACPExternalConfig{
			Command: executable, Args: args, Cwd: cwd, Env: entry.Env,
			ConnectTimeout: time.Duration(timeout) * time.Second, CloseTimeout: config.Timeouts.SessionWrite(),
		}
	}
	external := subagent.NewACPBackend(configs, config.Tools.TaskConcurrency)
	external.ResolveSource = c.taskSource
	external.History = c.taskHistory
	external.Event = func(ctx context.Context, e subagent.Event) error {
		e.RuntimeMode = c.Store.Meta().RuntimeMode
		return c.recordTask(ctx, e)
	}
	return external, nil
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

func (c *Conversation) recordTask(ctx context.Context, e subagent.Event) error {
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

func (c *Conversation) Call(mode prompt.Mode) core.AgentStreamCall {
	return c.call(mode, nil)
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

func (c *Conversation) turnTools(tracked *planRun, runtime *runtool.Runtime) ([]modelapi.AgentTool, *plantool.Memory) {
	items := append(slices.Clone(c.items), c.channels.Load().Tools(c.Workspace.Native, true)...)
	// View tools capture their options. Rebind them for each turn so a model
	// switch or catalog refresh also updates image normalization.
	for i, item := range items {
		if item.Info().Name == "view" {
			files := c.Workspace.files()
			files.ImageOptions = imageOptions(c.ImageLimits())
			items[i] = hostPathTools([]modelapi.AgentTool{files.View()})[0]
			break
		}
	}
	checklist := c.plan
	if tracked != nil {
		read, update := c.trackedPlanTools(tracked.Plan.ID)
		for i, item := range items {
			switch item.Info().Name {
			case "clara__plan__get":
				items[i] = read
			case "clara__plan__update":
				items[i] = update
			}
		}
		checklist = nil
	}
	if runtime.Mode == core.Persistent && !runtime.Planning {
		items = append(items, runtime.Sleep())
	}
	return items, checklist
}

func (c *Conversation) call(mode prompt.Mode, tracked *planRun) core.AgentStreamCall {
	role := ""
	var compaction session.Compaction
	runtime := c.turnRuntime(mode, tracked)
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
		CodeMode:     &core.CodeMode{Subagents: c.tasks, Recover: subagent.SubagentRecovery(c.Store.SubagentReceipt)},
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
			if err := c.Session.CheckpointEvent(context.Background(), "runtime", runtool.State{Phase: "running", Round: runtime.State.Round}); err != nil {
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
		case modelapi.StreamPartTypeTextStart, modelapi.StreamPartTypeTextEnd, modelapi.StreamPartTypeToolInputStart:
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
	if mode == prompt.Plan {
		call.AuthorizeTool = plantool.Exploration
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
		case "clara__plan__update":
			if _, failed := modelapi.AsToolResultOutputType[modelapi.ToolResultOutputContentError](result.Result); failed {
				return nil
			}
			var plan plantool.State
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
	question.Bind(&call)
	return call
}

func (c *Conversation) Start(ctx context.Context, mode prompt.Mode, text string) (*core.Run, error) {
	return c.StartWithAttachments(ctx, mode, text, nil)
}

func (c *Conversation) StartWithAttachments(ctx context.Context, mode prompt.Mode, text string, saved []session.Attachment) (*core.Run, error) {
	return c.start(ctx, mode, text, saved, nil)
}

func (c *Conversation) StartQueued(ctx context.Context, mode prompt.Mode, queued []core.QueuedInput) (*core.Run, error) {
	return c.start(ctx, mode, "", nil, queued)
}

func (c *Conversation) start(ctx context.Context, mode prompt.Mode, text string, saved []session.Attachment, queued []core.QueuedInput) (*core.Run, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	if err := c.ensureModel(ctx); err != nil {
		return nil, err
	}
	files, err := c.prepareAttachments(ctx, saved)
	if err != nil {
		return nil, err
	}
	call := c.Call(mode)
	if mode == prompt.Plan {
		ctx = session.WithPlanning(ctx)
	}
	call.Prompt = text
	call.Files = files
	for _, input := range queued {
		call.Messages = append(call.Messages, input.Message)
	}
	return c.startRun(ctx, call, true)
}

type preparation struct {
	workspace   *Workspace
	runtime     *runtool.Runtime
	inspect     bool
	preview     *prompt.Window
	previewBase *string
	compact     bool
	compaction  *session.Compaction
	task        *subagent.Scope
	assignment  *prompt.Fragment
	tracked     *planRun
}

func (c *Conversation) prepare(inputMode prompt.Mode, role string, model modelapi.LanguageModel, registered []modelapi.AgentTool, plan *plantool.Memory, foreground bool, options preparation) core.PrepareStepFunction {
	profile := profileOf(model)
	system, baseErr := options.workdir(c).systemPrompt(c.Host.Config.Home, prompt.Config{Subagent: !foreground, Role: role})
	summaryBase := prompt.WithModelInstructions(system, profile.AllRequestsPrompt, "")
	base := prompt.WithModelInstructions(summaryBase, "", profile.AgentPrompt)
	var background prompt.BackgroundSummary
	var edits contextEdits
	return func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		if baseErr != nil {
			return ctx, core.PrepareStepResult{}, baseErr
		}
		ctx = core.WithToolLimits(ctx, c.Host.toolLimits(c.Store))
		mode := inputMode
		if foreground {
			ctx = plantool.WithMode(ctx, mode == prompt.Plan)
		} else if plantool.InMode(ctx) {
			mode = prompt.Plan
		}
		readOnly := readOnlyRole(role) && !plantool.InMode(ctx)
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
		rewrite := edits.take()
		if rewrite != nil {
			history, err = rewrite.apply(history, inputs)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			window = rewrite.window
			step.Messages = history
		}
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
				tasks = slices.DeleteFunc(tasks, func(task subagent.Info) bool { return task.Archived })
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
		compactor.SummarySystem = &summaryBase
		request, nextWindow, err := window.PrepareInputs(history, fragments, base, inputs)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if options.inspect {
			if options.preview != nil {
				*options.preview = nextWindow
				if options.previewBase != nil {
					*options.previewBase = base
				}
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
			if !compactor.Force && profile.CloudLimits != nil && profile.Images() && len(history) > prompt.PendingInputCount(step) {
				compactor.Force = exceedsImageBudget(projected, definitions, profile.ImageLimits(config.Images))
			}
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
		if rewrite != nil && compacted == nil {
			result.History = history
			if options.compaction != nil {
				options.compaction.DurationMS = new(rewrite.duration.Milliseconds())
			}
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
		if policy.has["clara__context__fold"] || policy.has["clara__context__compress"] {
			observed := history
			if compacted != nil {
				observed = compacted
			}
			budget := c.compactor(profile)
			budget.SummarySystem = &summaryBase
			budget.Definitions = definitions
			budget.OnCompaction = compactor.OnCompaction
			budget.OnRetry = compactor.OnRetry
			ctx = edits.bind(ctx, observed, nextWindow, base, model, budget)
		}
		return ctx, result, nil
	}
}

func jsonText(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func (c *Conversation) Skills(ctx context.Context) ([]Skill, error) {
	return c.Workspace.skills(ctx, c.Host.Config.Home)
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
	items := append(slices.Clone(c.items), c.channels.Load().Tools(c.Workspace.Native, true)...)
	prepare := c.prepare(mode, "", c.model, items, c.plan, true, preparation{compact: true, compaction: &compaction})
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
	ctx = core.WithToolLimits(ctx, c.Host.toolLimits(c.Store))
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
	if c.deliveryDone != nil {
		<-c.deliveryDone
	}
	c.CancelSuggestion()
	c.suggestionJobs.Wait()
	// Each owner can have its own pending checkpoint after cancellation.
	closeOwner := func(finish func(context.Context) error) error {
		ctx, cancel := context.WithTimeout(context.Background(), cmp.Or(c.Host.Config.Timeouts.SessionWrite(), 12*time.Second))
		defer cancel()
		return finish(ctx)
	}
	var err error
	if c.Session != nil {
		err = errors.Join(err, closeOwner(c.Session.Close))
	}
	if c.tasks != nil {
		err = errors.Join(err, closeOwner(c.tasks.Close))
	}
	if c.external != nil {
		tasks, listErr := c.external.List(context.Background())
		err = errors.Join(err, listErr)
		for _, task := range tasks {
			err = errors.Join(err, closeOwner(func(ctx context.Context) error {
				return c.external.CloseTask(ctx, task.ID)
			}))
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
