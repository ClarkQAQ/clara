package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/mcp"

	"clara/internal/session"
	"clara/internal/setting"
)

type Host struct {
	Config setting.Config
	Models func(context.Context, string) (modelapi.LanguageModel, error)
	// ACPStandaloneWorkspace is its own root even inside a Git checkout.
	ACPStandaloneWorkspace string
	now                    func() time.Time
}

type Conversation struct {
	Host      Host
	Workspace Workspace
	Store     *session.Store
	Session   *core.Session
	Questions *Questions
	sessionMu sync.RWMutex
	startMu   sync.Mutex

	model             modelapi.LanguageModel
	plan              *toolapi.MemoryPlan
	items             []modelapi.AgentTool
	commands          *toolapi.Commands
	mcp               *mcp.Manager
	tasks             *toolapi.TaskScope
	backend           toolapi.TaskBackend
	external          *toolapi.ACPTaskBackend
	cancel            context.CancelFunc
	activities        *activityLog
	commandSequence   atomic.Uint64
	backgroundUpdates chan struct{}
	monitorDone       chan struct{}
	backgroundMu      sync.Mutex
	backgroundErr     error
}

func (h Host) Open(ctx context.Context, workspace Workspace, store *session.Store, ask *Questions, extra []mcp.ServerConfig) (*Conversation, error) {
	return h.open(ctx, workspace, store, ask, extra, nil)
}

func (h Host) OpenWithMCPProgress(ctx context.Context, workspace Workspace, store *session.Store, ask *Questions, report func(mcp.StartupProgress)) (*Conversation, error) {
	return h.open(ctx, workspace, store, ask, nil, report)
}

func (h Host) open(ctx context.Context, workspace Workspace, store *session.Store, ask *Questions, extra []mcp.ServerConfig, report func(mcp.StartupProgress)) (*Conversation, error) {
	meta := store.Meta()
	reloaded, err := h.Config.Reload(ctx, workspace.Cwd, workspace.Root)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	h.Config = reloaded
	if meta.Provider != "" && len(h.Config.Providers) > 0 {
		h.Config, err = h.Config.SelectProvider(meta.Provider)
		if err != nil {
			return nil, errors.Join(err, store.Close())
		}
	}
	if meta.ID == "" && h.Config.DefaultModel != "" {
		store.SetInitialModel(h.Config.DefaultModel, string(h.Config.Models[h.Config.DefaultModel].Effort))
		meta = store.Meta()
	}
	if meta.ID != "" && h.Config.Options.ManagedModels != "" {
		selection, exists := h.Config.Models[meta.Model]
		name, effort, plan := meta.Model, meta.Effort, meta.PlanEffort
		if !exists {
			name = h.Config.DefaultModel
			selection = h.Config.Models[name]
		}
		if !exists || !selection.Allows(modelapi.ReasoningEffort(effort)) {
			effort = string(selection.Effort)
		}
		if !exists || !selection.Allows(modelapi.ReasoningEffort(plan)) {
			plan = string(selection.Effort)
		}
		if name != meta.Model || effort != meta.Effort || plan != meta.PlanEffort {
			if err := store.SetSelection(h.Config.ModelProvider, name, effort, plan); err != nil {
				return nil, errors.Join(err, store.Close())
			}
			meta = store.Meta()
		}
	}
	if meta.ID == "" || meta.Provider == "" {
		planEffort := meta.PlanEffort
		if planEffort == "" {
			planEffort = string(h.Config.PlanEffort)
		}
		store.SetPendingSelection(h.Config.ModelProvider, planEffort)
	}
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	c := &Conversation{Host: h, Workspace: workspace, Store: store, Questions: ask,
		plan: &toolapi.MemoryPlan{}, cancel: cancel}
	cleanup := func(err error) (*Conversation, error) {
		return nil, errors.Join(err, c.Close())
	}
	model, err := h.model(ctx, meta.Model, meta.Effort)
	if err != nil {
		return cleanup(err)
	}
	c.model = model
	c.commands = toolapi.NewCommands(observedRunner{runner{workspace, toolapi.NewLocal()}})
	c.commands.Context = lifetime
	c.commands.NoDefaultTimeout = true
	files := workspace.files()
	c.items = append(hostPathTools(files.All()), c.command(c.commands.ExecCommand(), "main"), c.command(c.commands.WriteStdin(), "main"),
		toolapi.GetPlan(c.plan), toolapi.UpdatePlan(c.plan))
	c.items = append(c.items, c.messageSearch())
	webSearch, err := h.Config.WebSearchProvider()
	if err != nil {
		return cleanup(err)
	}
	c.items = append(c.items, toolapi.NewSearch(webSearch).Tools(h.Config.Tools.WebSearch.FetchEnabled)...)
	if ask != nil {
		c.items = append(c.items, ask.Tool())
	}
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
	manager := toolapi.NewTaskManager(c.buildTask, 4, 3)
	allowed := make([]string, 0, len(c.items)+8)
	for _, tool := range append(slices.Clone(c.items), taskTools(&toolapi.TaskScope{})...) {
		allowed = append(allowed, tool.Info().Name)
	}
	allowed = append(allowed, "image_view", "read_skill", "read_skill_resource")
	c.tasks = manager.Scope(lifetime, "", toolapi.ScopeOptions{
		AllowedTools: allowed,
		History: func() []modelapi.Message {
			c.sessionMu.RLock()
			defer c.sessionMu.RUnlock()
			return c.Session.Messages()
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
		c.external = toolapi.NewACPTaskBackend(configs, 2)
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
	c.items = append(c.items, taskTools(backend)...)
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
	c.backgroundUpdates = make(chan struct{}, 1)
	c.monitorDone = make(chan struct{})
	c.commands.OnChange = c.onTerminal
	go c.watchTerminals(lifetime)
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
	return c.ChangeSelection(ctx, c.Host.Config.ModelProvider, name, effort, prompt.Execute)
}

func (c *Conversation) Call(mode prompt.Mode, review bool) core.AgentStreamCall {
	return c.call(mode, review, nil)
}

func (c *Conversation) call(mode prompt.Mode, review bool, tracked *planRun) core.AgentStreamCall {
	role := ""
	if review {
		mode, role = prompt.Plan, "reviewer"
	}
	var compaction session.Compaction
	items := c.items
	checklist := c.plan
	if tracked != nil {
		items = slices.DeleteFunc(slices.Clone(items), func(item modelapi.AgentTool) bool {
			name := item.Info().Name
			return name == "get_plan" || name == "update_plan"
		})
		items = append(items, c.trackedPlanTools(tracked.Plan.ID)...)
		checklist = nil
	}
	call := core.AgentStreamCall{PrepareStep: c.prepare(mode, role, c.model, items, checklist, true, preparation{compaction: &compaction, tracked: tracked})}
	retries := 3
	if n := c.CurrentConfig().Connection().RequestMaxRetries; n != nil {
		retries = *n
	}
	call.MaxRetries = new(retries)
	effort := modelapi.ReasoningEffort(c.ModeEffort(mode))
	if effort != "" {
		call.ProviderOptions.ReasoningEffort = &effort
	}
	attempt := 0
	responseStarted := false
	call.OnStepStart = func(step int) error {
		attempt = 0
		responseStarted = false
		return c.Session.Emit(context.Background(), "model.started", map[string]int{"step": step})
	}
	call.OnChunk = func(part modelapi.StreamPart) error {
		if !responseStarted && part.Type != modelapi.StreamPartTypeWarnings && part.Type != modelapi.StreamPartTypeError {
			responseStarted = true
			if err := c.Session.Emit(context.Background(), "model.responding", nil); err != nil {
				return err
			}
		}
		switch part.Type {
		case modelapi.StreamPartTypeTextStart, modelapi.StreamPartTypeTextEnd, modelapi.StreamPartTypeReasoningStart, modelapi.StreamPartTypeReasoningEnd:
			return c.Session.Emit(context.Background(), string(part.Type), part)
		}
		return nil
	}
	call.OnStreamReset = func() error {
		responseStarted = false
		return nil
	}
	call.OnRetry = func(err *core.ProviderError, delay time.Duration) {
		attempt++
		failure := session.Failure{Kind: "connection", Message: "Connection interrupted"}
		if err != nil {
			failure = session.DescribeFailure(err)
		}
		failure.Message = c.Host.Config.Redact(failure.Message)
		_ = c.Session.Emit(context.Background(), "model.retry", session.RetryStatus{Attempt: attempt, Limit: retries, DelayMS: delay.Milliseconds(), Kind: failure.Kind, Message: failure.Message})
	}
	call.OnToolCall = func(call modelapi.ToolCallContent) error {
		if call.ToolName == "exec_command" || call.ToolName == "write_stdin" {
			return nil
		}
		return c.activities.start(call)
	}
	call.OnError = func(err error) {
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
		call.AuthorizeTool = planToolAuthorizer(planShellEnabled(role, true))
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
		if result.ToolName != "exec_command" && result.ToolName != "write_stdin" {
			if err := c.activities.complete(result); err != nil {
				return err
			}
		}
		switch result.ToolName {
		case "update_plan":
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
			return c.Session.Emit(context.Background(), "plan.updated", plan)
		}
		return nil
	}
	return call
}

func (c *Conversation) Start(ctx context.Context, mode prompt.Mode, text string, review bool) (*core.Run, error) {
	return c.StartWithFiles(ctx, mode, text, review, nil)
}
func (c *Conversation) StartWithFiles(ctx context.Context, mode prompt.Mode, text string, review bool, files []modelapi.FilePart) (*core.Run, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	files, err := c.prepareRunFiles(ctx, mode, review, files)
	if err != nil {
		return nil, err
	}
	call := c.Call(mode, review)
	if mode == prompt.Plan && !review {
		ctx = session.WithPlanning(ctx)
	}
	call.Prompt = text
	call.Files = files
	return c.Session.Start(ctx, call)
}

func (c *Conversation) prepareRunFiles(ctx context.Context, mode prompt.Mode, review bool, files []modelapi.FilePart) ([]modelapi.FilePart, error) {
	files, err := c.prepareFiles(ctx, files)
	if err != nil {
		return nil, err
	}
	if err := c.compactRunHistory(ctx, mode); err != nil {
		return nil, err
	}
	if review && !c.Workspace.Git {
		return nil, errors.New("/review requires a Git working tree")
	}
	return files, nil
}

func (c *Conversation) compactRunHistory(ctx context.Context, mode prompt.Mode) error {
	if session.MediaBytes(c.Session.Messages()) > 16<<20 {
		return c.Compact(ctx, mode)
	}
	return nil
}

type preparation struct {
	inspect    bool
	compact    bool
	compaction *session.Compaction
	assignment *prompt.Fragment
	tracked    *planRun
}

func planShellEnabled(role string, foreground bool) bool {
	return foreground && role == ""
}

func planToolAuthorizer(allowShell bool) core.ToolAuthorizer {
	if !allowShell {
		return toolapi.PlanOnly
	}
	return func(ctx context.Context, info modelapi.ToolInfo, call modelapi.ToolCall) error {
		if info.Effect == toolapi.EffectExecute && (info.Name == "exec_command" || info.Name == "write_stdin") {
			return ctx.Err()
		}
		return toolapi.PlanOnly(ctx, info, call)
	}
}

func (c *Conversation) prepare(mode prompt.Mode, role string, model modelapi.LanguageModel, registered []modelapi.AgentTool, plan *toolapi.MemoryPlan, foreground bool, options preparation) core.PrepareStepFunction {
	allowPlanShell := mode == prompt.Plan && planShellEnabled(role, foreground)
	base := prompt.Default("base")
	return func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		if options.compaction != nil {
			*options.compaction = session.Compaction{}
		}
		rules, err := c.Workspace.instructionFragments(ctx, c.Host.Config.Home)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		skills, skillTools, err := c.Workspace.skills(ctx, c.Host.Config.Home)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		profile := profileOf(model)
		items := slices.Clone(registered)
		if profile.Images() {
			items = append(items, c.imageTool(profile))
		}
		if skillTools != nil {
			items = append(items, skillTools...)
		}
		if foreground && mode == prompt.Execute {
			items = append(items, c.mcp.Tools()...)
		}
		items = c.configureTools(items, profile)
		overrides := map[string]string{}
		overrides["tasks"] = prompt.Default("tasks") + "\n\nClara built-in roles: general can implement changes and run commands; explorer and reviewer are read-only and cannot run Shell commands. Configured external ACP roles are listed separately when available. Do not invent roles such as worker or planner. A minimal read-only delegation is spawn_agent {\"task_name\":\"repo_survey\",\"role\":\"explorer\",\"message\":\"Inspect go.mod and the top-level directories using file tools. Do not modify files. Report the module name and directory responsibilities with supporting paths.\"}. After it returns an id, wait with wait_agent {\"target\":\"<returned id>\",\"timeout_ms\":10000}. Use the returned id, not the placeholder."
		overrides["workspace_rules"] = prompt.Default("workspace_rules") + "\nClara Code already injects global instructions and current-directory project rules. fs_instructions queries project files only; no project instructions does not mean no global instructions. For new files, query the destination path before writing."
		if role == "reviewer" && foreground {
			items = append(items, c.Workspace.reviewTool())
			overrides["review"] = prompt.Default("review") + "\nCall review_changes to inspect staged, unstaged and untracked changes. " +
				"Read untracked text with the read tool. Report actionable findings with file and line locations, or state that none were found."
		}
		if mode == prompt.Plan {
			authorize := planToolAuthorizer(allowPlanShell)
			items = slices.DeleteFunc(items, func(item modelapi.AgentTool) bool {
				return authorize(context.Background(), item.Info(), modelapi.ToolCall{}) != nil
			})
		}
		config := prompt.Config{Mode: mode, Role: role, Tools: items, Overrides: overrides, Parameters: c.promptParameters()}
		fragments := append(c.hostPolicies(mode, role, foreground, allowPlanShell), prompt.Policy(config)...)
		fragments = append(fragments, rules...)
		fragments = append(fragments, c.environmentFragments(mode == prompt.Plan && !allowPlanShell)...)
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
				state.Plan = tracked.document + "\n\n" + jsonText(planContext(plan, checklist)) +
					"\nUse update_plan to record progress. Use status completed with verification evidence after all acceptance criteria are met, or blocked with the concrete blocker when progress requires outside input."
			}
		}
		if foreground && mode == prompt.Execute {
			if tasks, err := c.backend.List(ctx); err == nil && len(tasks) > 0 {
				for i := range tasks {
					tasks[i].Result = ""
				}
				state.Tasks = jsonText(tasks)
			}
		}
		for _, item := range []struct{ kind, text string }{{"plan", state.Plan}, {"tasks", state.Tasks}} {
			fragments = append(fragments, prompt.Fragment{Kind: item.kind, Source: "host", Lifecycle: "step", Role: modelapi.MessageRoleUser, Text: item.text})
		}
		if terminals := c.terminalSummaries(); len(terminals) > 0 {
			fragments = append(fragments, prompt.Fragment{Kind: "background_terminals", Source: "current process", Lifecycle: "step", Role: modelapi.MessageRoleUser, Text: jsonText(terminals)})
		}
		if c.Store.Meta().LegacyPathContext {
			fragments = append(fragments, prompt.Fragment{Kind: "path_migration", Source: "host", Lifecycle: "session", Role: modelapi.MessageRoleUser, Text: "Older transcript entries used /foo to mean a file under " + c.Workspace.Root + ". That old virtual mapping no longer applies. Re-resolve the target and read it again before editing; old snapshots are invalid. New calls use native host paths."})
		}
		if len(skills) > 0 {
			var catalog strings.Builder
			for _, skill := range skills {
				fmt.Fprintf(&catalog, "- %s: %s (source: %s)\n", skill.Name, skill.Description, skill.Source)
			}
			fragments = append(fragments, prompt.Fragment{Kind: "skills", Source: "skill discovery", Scope: c.Workspace.Cwd, Lifecycle: "step", Role: modelapi.MessageRoleUser, Text: catalog.String()})
		}
		if foreground && mode == prompt.Execute && len(c.Host.Config.ACP) > 0 {
			names := make([]string, 0, len(c.Host.Config.ACP))
			for name := range c.Host.Config.ACP {
				names = append(names, name)
			}
			slices.Sort(names)
			fragments = append(fragments, prompt.Fragment{Kind: "external_agents", Source: "host configuration", Lifecycle: "step", Role: modelapi.MessageRoleUser, Text: jsonText(names)})
		}
		history := step.Messages
		if options.assignment != nil {
			fragments = append(fragments, *options.assignment)
		}
		compactor := c.compactor(profile)
		compactor.Force = options.compact
		window, err := prompt.LoadWindow(step.ContextState)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		window = migrateEnvironmentWindow(window)
		current := fragments
		if compactor.Force && window.Matches(history) {
			current = window.Snapshot
		}
		request, nextWindow, err := window.PrepareWithBase(history, current, base)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if options.inspect {
			if compactor.Project != nil {
				request = compactor.Project(request)
			}
			return ctx, core.PrepareStepResult{Model: model, Tools: items, Messages: request}, nil
		}
		compactor.Transcript = nextWindow.Prefix
		compactor.Assemble = func(messages []modelapi.Message) ([]modelapi.Message, error) {
			assembled, _, err := window.Prepare(messages, current)
			return assembled, err
		}
		compactor.AssembleCompacted = func(messages []modelapi.Message, _ []int) ([]modelapi.Message, error) {
			assembled, _, err := (prompt.Window{}).Prepare(messages, fragments)
			return assembled, err
		}
		definitions := toolDefinitions(items)
		wireAPI := c.CurrentConfig().Connection().WireAPI
		signature, err := requestSignature(model, wireAPI, profile.Images(), base, definitions)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if !compactor.Force {
			activeHistory, activeRequest := history, request
			if len(step.Steps) == 0 {
				pending := prompt.ActiveTurn(history)
				compactor.PendingFrom = &pending
				activeHistory = history[:pending]
				activeRequest, err = compactor.Transcript(activeHistory)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				baseMessage := modelapi.NewDeveloperMessage(base)
				baseMessage.Metadata = &modelapi.MessageMetadata{Kind: "context"}
				activeRequest = append([]modelapi.Message{baseMessage}, activeRequest...)
			}
			tokens := int64(0)
			if len(activeHistory) > 0 {
				var meta session.Meta
				if foreground && len(step.Steps) == 0 {
					meta = c.Store.Meta()
				}
				tokens, err = activeContextTokens(step, meta, window, signature, activeHistory, activeRequest, definitions, compactor.Project)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
			}
			compactor.ActiveContextTokens = &tokens
		}
		started := time.Now()
		compacted, err := compactor.Fit(ctx, model, base, history, items)
		elapsed := time.Since(started)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if compacted != nil {
			request, nextWindow, err = (prompt.Window{}).PrepareWithBase(compacted, fragments, base)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			projected := request
			if compactor.Project != nil {
				projected = compactor.Project(request)
			}
			estimate, err := prompt.Measure("", projected, definitions)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			nextWindow.CompactedTokens = new(estimate.Tokens)
		}
		nextWindow.RequestSignature = signature
		checkpoint, err := nextWindow.Marshal()
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if compacted != nil && options.compaction != nil {
			options.compaction.DurationMS = new(elapsed.Milliseconds())
		}
		return ctx, core.PrepareStepResult{Model: model, Tools: items, Messages: request, History: compacted, ContextState: checkpoint}, nil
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
	old := c.Session
	if old.Active() != nil {
		return errors.New("finish or cancel the current turn before compacting")
	}
	history := old.Messages()
	if len(history) == 0 {
		return errors.New("there is no conversation to compact")
	}
	mode := prompt.Execute
	if len(modes) > 0 {
		mode = modes[0]
	}
	var compaction session.Compaction
	prepare := c.prepare(mode, "", c.model, c.items, c.plan, true, preparation{compact: true, compaction: &compaction})
	_, result, err := prepare(ctx, core.PrepareStepFunctionOptions{Messages: history, ContextState: old.ContextState()})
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
	if c.monitorDone != nil {
		<-c.monitorDone
	}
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
	if c.commands != nil {
		err = errors.Join(err, c.commands.Close())
	}
	return errors.Join(err, c.mcp.Close(), c.Store.Close())
}

func (c *Conversation) ProjectLabel() string {
	return filepath.Base(c.Workspace.Root)
}

func (c *Conversation) QueueInput(ctx context.Context, run *core.Run, text string, follow bool) (bool, error) {
	return c.QueueFiles(ctx, run, text, follow, nil)
}
func (c *Conversation) QueueFiles(ctx context.Context, run *core.Run, text string, follow bool, files []modelapi.FilePart) (bool, error) {
	files, err := c.prepareFiles(ctx, files)
	if err != nil {
		return false, err
	}
	attachments, err := AttachmentsFromFiles(c.Host.Config.Home, files)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if follow {
		err = run.FollowUp(modelapi.NewUserMessage(text, files...))
	} else {
		err = run.Steer(modelapi.NewUserMessage(text, files...))
	}
	if err != nil {
		return false, err
	}
	return true, c.Store.RecordFiles(run.ID, text, attachments)
}
