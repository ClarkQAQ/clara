package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/util/errs"
	"clara/pkg/util/id"
)

type planModeKey struct{}

// WithPlanMode supplies the host's current mode to delegated work.
func WithPlanMode(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, planModeKey{}, enabled)
}

func InPlanMode(ctx context.Context) bool {
	enabled, _ := ctx.Value(planModeKey{}).(bool)
	return enabled
}

type TaskSpec struct {
	Location     *TaskLocation `json:"location,omitempty"`
	script       *subagentSpec
	Sources      []DecisionSource `json:"sources,omitempty"`
	Acceptance   []string         `json:"acceptance,omitempty"`
	DisplayName  string           `json:"display_name,omitempty"`
	verification bool
	Name         string `json:"task_name"`
	Role         string `json:"role"`
	Message      string `json:"message"`
	Model        string `json:"model,omitempty"`
	Reasoning    string `json:"reasoning,omitempty"`
	Fork         bool   `json:"fork_history,omitempty"`
	// ResumeSessionID identifies an existing session for a configured external ACP role.
	ResumeSessionID string `json:"resume_session_id,omitempty"`
}

type TaskInfo struct {
	choice           *subagentModelChoice
	inherited        bool
	Structured       json.RawMessage `json:"result_object,omitempty"`
	Archived         bool            `json:"archived,omitempty"`
	Model            string          `json:"model,omitempty"`
	Location         *TaskLocation   `json:"location,omitempty"`
	Tools            []string        `json:"tools,omitempty"`
	ReceivedRevision int64           `json:"received_revision,omitempty"`
	ConsumedRevision int64           `json:"consumed_revision,omitempty"`
	Unconsumed       []int64         `json:"unconsumed,omitempty"`
	Unconfirmed      []int64         `json:"prior_unconfirmed,omitempty"`
	Acceptance       []string        `json:"acceptance,omitempty"`
	Sources          []DecisionQuote `json:"sources,omitempty"`
	Report           *TaskReport     `json:"report,omitempty"`
	priorChecks      map[string]bool
	paged            bool
	DisplayName      string `json:"display_name,omitempty"`
	Path             string `json:"path,omitempty"`
	ID               string `json:"id"`
	Name             string `json:"name"`
	Role             string `json:"role"`
	Status           string `json:"status"`
	Result           string `json:"result,omitempty"`
	Error            string `json:"error,omitempty"`
}

type TaskBackend interface {
	Spawn(context.Context, TaskSpec) (TaskInfo, error)
	Send(context.Context, string, string, bool) error
	Wait(context.Context, string, time.Duration) (TaskInfo, error)
	Interrupt(context.Context, string) error
	List(context.Context) ([]TaskInfo, error)
	CloseTask(context.Context, string) error
}

type TaskSetup struct {
	Provider, ModelName, RuntimeMode string
	Effort                           string
	MaxRetries                       *int
	OnRetry                          func(context.Context, *core.ProviderError, time.Duration)
	Model                            model.LanguageModel
	Tools                            []Tool
	// DynamicToolNames permits preparation-time tools, bounded by the parent scope.
	DynamicToolNames []string
	Instructions     string
	PrepareStep      core.PrepareStepFunction
	CaptureInput     func(context.Context, model.Message) (json.RawMessage, error)
	Authorize        core.ToolAuthorizer
}

type TaskFactory func(context.Context, TaskSpec, *TaskScope) (TaskSetup, error)

type TaskManager struct {
	build    TaskFactory
	maxDepth int
	slots    chan struct{}
	mu       sync.Mutex
	tasks    map[string]*taskEntry
}

func (m *TaskManager) setup(ctx context.Context, spec TaskSpec, child *TaskScope) (TaskSetup, error) {
	setup, err := m.build(ctx, spec, child)
	if err != nil {
		return TaskSetup{}, err
	}
	if setup.Model == nil {
		return TaskSetup{}, errs.New(errs.CodeInvalidArgument, "task factory returned no model")
	}
	if spec.Reasoning != "" {
		setup.Effort = spec.Reasoning
	}
	return setup, nil
}

type ScopeOptions struct {
	DefaultRole   string
	ResolveSource SourceResolver
	Event         func(context.Context, TaskEvent) error
	OnJoin        func(active bool)
	Usage         func(context.Context, model.Usage) error
	AllowedTools  []string
	// MCPTools returns the host's current catalog at each model request.
	MCPTools  func(model.LanguageModel) []Tool
	History   func() []model.Message
	Authorize core.ToolAuthorizer
	Publish   func(context.Context, TaskInfo) error
}

type TaskScope struct {
	extras         []Tool
	disableHandoff bool
	trace          *taskTrace
	path           string
	parent         *TaskScope
	wake           chan struct{}
	mail           []TaskInfo
	manager        *TaskManager
	lifetime       context.Context
	cancel         context.CancelFunc
	id             string
	depth          int
	options        ScopeOptions
}

type taskEntry struct {
	reports       map[*TaskScope]bool
	history       []model.Message
	dirty         bool
	quiet         bool
	spec          TaskSpec
	configure     func(TaskSpec, TaskSetup) error
	waiters       []*subagentWait
	inputMu       sync.Mutex
	startRevision int64
	evidenceStep  int
	parent        string
	info          TaskInfo
	child         *TaskScope
	session       *core.Session
	run           *core.Run
	done          chan struct{}
	call          core.AgentStreamCall
	publishErr    error
}

func NewTaskManager(build TaskFactory, concurrency, depth int) *TaskManager {
	if concurrency <= 0 {
		concurrency = 4
	}
	if depth <= 0 {
		depth = 3
	}
	return &TaskManager{build: build, maxDepth: depth, slots: make(chan struct{}, concurrency), tasks: map[string]*taskEntry{}}
}

func (m *TaskManager) Scope(ctx context.Context, parent string, options ScopeOptions) *TaskScope {
	lifetime, cancel := context.WithCancel(ctx)
	options.AllowedTools = slices.Clone(options.AllowedTools)
	if parent == "" {
		parent = id.New("scope")
	}
	return &TaskScope{path: "/root", wake: make(chan struct{}, 1), manager: m, lifetime: lifetime, cancel: cancel, id: parent, options: options}
}

func (s *TaskScope) Spawn(ctx context.Context, spec TaskSpec) (TaskInfo, error) {
	return s.spawn(ctx, spec, nil)
}

func (s *TaskScope) spawn(ctx context.Context, spec TaskSpec, priorEntry *taskEntry) (TaskInfo, error) {
	if err := errors.Join(ctx.Err(), s.lifetime.Err()); err != nil {
		return TaskInfo{}, err
	}
	if s.depth >= s.manager.maxDepth {
		return TaskInfo{}, errs.New(errs.CodeLimit, "delegation depth reached; complete this task with the available tools instead of spawning another child")
	}
	if err := validateTaskSpec(spec); err != nil {
		return TaskInfo{}, err
	}
	if spec.ResumeSessionID != "" {
		return TaskInfo{}, errs.New(errs.CodeInvalidArgument, "resume_session_id requires a configured external ACP role")
	}
	a, err := taskAssignment(ctx, taskInstruction{Sources: spec.Sources}, spec.Message, spec.Acceptance, s.options.ResolveSource)
	if err != nil {
		return TaskInfo{}, err
	}
	a.Revision = 1
	if priorEntry != nil {
		a.Revision = priorEntry.info.ReceivedRevision + 1
	}
	spec.Message = a.Prompt()
	m := s.manager
	if m.build == nil {
		return TaskInfo{}, errs.ErrUnsupported
	}
	var prior map[string]bool
	if len(a.Acceptance) != 0 {
		prior = priorChecks(s.options.History)
	}
	// A batch of waiting scripts can outnumber available workers. Queue the
	// excess outside the manager lock so completed children can return slots.
	if _, waiting := ctx.Value(subagentWaitKey{}).(*subagentWait); waiting && s.parent == nil {
		select {
		case m.slots <- struct{}{}:
		case <-ctx.Done():
			return TaskInfo{}, ctx.Err()
		case <-s.lifetime.Done():
			return TaskInfo{}, s.lifetime.Err()
		}
	} else {
		select {
		case m.slots <- struct{}{}:
		default:
			return TaskInfo{}, errs.New(errs.CodeBusy, "all child agent slots are occupied; wait for an existing task before spawning another")
		}
	}
	m.mu.Lock()
	if priorEntry != nil && m.tasks[priorEntry.info.ID] != priorEntry {
		m.mu.Unlock()
		<-m.slots
		return TaskInfo{}, errs.ErrConflict
	}
	if found := s.lookupLocked(spec.Name); found != nil && found != priorEntry && !found.info.Archived {
		m.mu.Unlock()
		<-m.slots
		if spec.script != nil {
			return TaskInfo{}, errs.New(errs.CodeConflict, "name is already in use. Continue with clara__subagent__send or choose another name")
		}
		return TaskInfo{}, errs.New(errs.CodeConflict, "task_name is already in use; reuse its returned id with followup_task, or choose a different task_name")
	}
	info := TaskInfo{DisplayName: strings.TrimSpace(spec.DisplayName), Path: s.path + "/" + spec.Name, ID: id.New("task"), Name: spec.Name, Role: spec.Role, Status: "starting"}
	info.Sources, info.Acceptance, info.priorChecks = a.Sources, a.Acceptance, prior
	if priorEntry != nil {
		info.ID = priorEntry.info.ID
		info.ReceivedRevision = priorEntry.info.ReceivedRevision
	}
	info.receive()
	entry := &taskEntry{spec: spec, startRevision: info.ReceivedRevision, parent: s.id, info: info, done: make(chan struct{})}
	m.tasks[info.ID] = entry
	m.mu.Unlock()

	lifetime, cancel := context.WithCancel(s.lifetime)
	child := &TaskScope{path: info.Path, parent: s, wake: make(chan struct{}, 1), manager: m, lifetime: lifetime, cancel: cancel, id: info.ID, depth: s.depth + 1, options: s.options}
	ready := false
	defer func() {
		if !ready {
			cancel()
			m.mu.Lock()
			delete(m.tasks, info.ID)
			if priorEntry != nil {
				m.tasks[info.ID] = priorEntry
			}
			close(entry.done)
			m.mu.Unlock()
			<-m.slots
		}
	}()
	setup, err := m.setup(ctx, spec, child)
	if err != nil {
		return TaskInfo{}, err
	}
	permitted, err := s.subagentPermissions(spec, setup)
	if err != nil {
		return TaskInfo{}, err
	}
	child.options.AllowedTools = permitted
	var report Tool
	if spec.verification {
		report = reportVerification()
		spec.Message = verificationInstructions + spec.Message
	} else if spec.script != nil && spec.script.reply != nil {
		report = spec.script.reply.tool
		spec.Message += "\nSubmit the final result using reply with arguments that match its schema."
	}
	if report != nil {
		child.options.AllowedTools = append(child.options.AllowedTools, report.Info().Name)
	}
	child.extras = s.subagentMCP(spec.Role, spec.script, setup.Model)
	if report != nil {
		child.extras = append(child.extras, report)
	}
	child.disableHandoff = spec.disableHandoff()
	initial := child.PromptTools(setup.Tools)
	info.applyTaskSettings(spec, setup, permitted)
	authorize := func(ctx context.Context, tool model.ToolInfo, call model.ToolCall) error {
		if !slices.Contains(child.options.AllowedTools, tool.Name) {
			return errs.ErrForbidden
		}
		if InPlanMode(ctx) {
			if err := PlanExploration(ctx, tool, call); err != nil {
				return err
			}
		}
		if s.options.Authorize != nil {
			if err := s.options.Authorize(ctx, tool, call); err != nil {
				return err
			}
		}
		if setup.Authorize != nil {
			return setup.Authorize(ctx, tool, call)
		}
		return nil
	}
	child.options.Authorize = authorize
	options := []core.AgentOption{core.WithTools(initial...), core.WithSystemPrompt(setup.Instructions)}
	if setup.MaxRetries != nil {
		options = append(options, core.WithMaxRetries(*setup.MaxRetries))
	}
	engine := core.NewAgent(setup.Model, options...)
	conversation, err := core.NewSession(lifetime, engine, nil)
	if err != nil {
		return TaskInfo{}, err
	}
	child.options.History = conversation.Messages
	child.trace = newTaskTrace(lifetime, child.options.Event, info, s.path)
	child.options.OnJoin = nil
	if child.trace != nil {
		child.options.OnJoin = func(active bool) { child.trace.activity("task.wait", active) }
		child.trace.identity.RuntimeMode = setup.RuntimeMode
		child.trace.identity.Model, child.trace.identity.ReasoningEffort = setup.ModelName, setup.Effort
		child.trace.verifier = spec.verification
	}
	var planning bool
	// Apply a live reconfiguration at a step boundary. In-flight calls finish
	// with the model, workspace and permissions that were offered to them.
	var applySettings func()
	call := core.AgentStreamCall{AuthorizeTool: authorize, PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		entry.inputMu.Lock()
		m.mu.Lock()
		if applySettings != nil {
			applySettings()
			applySettings = nil
		}
		script := entry.spec.script
		child.disableHandoff = entry.spec.disableHandoff()
		m.mu.Unlock()
		// Sample the host outside the task manager lock, then publish the step catalog.
		extras := s.subagentMCP(spec.Role, script, setup.Model)
		m.mu.Lock()
		child.extras = extras
		if script != nil && s.options.MCPTools != nil {
			allowed := slices.DeleteFunc(slices.Clone(child.options.AllowedTools), func(name string) bool { return strings.HasPrefix(name, "mcp__") })
			child.options.AllowedTools = append(allowed, toolNames(child.extras)...)
		}
		withReport := report != nil && (spec.verification || script != nil && script.reply != nil)
		if withReport {
			child.extras = append(child.extras, report)
		}
		m.mu.Unlock()
		entry.inputMu.Unlock()
		// Follow-ups wait until idle. Apply their mode only when the input reaches the model.
		if step.StepNumber == 0 {
			planning = InPlanMode(ctx)
		}
		if n := len(step.Messages); n != 0 {
			last := step.Messages[n-1]
			if last.Role == model.MessageRoleUser && last.Metadata != nil && last.Metadata.PlanMode != nil {
				planning = *last.Metadata.PlanMode
			}
		}
		ctx = WithPlanMode(ctx, planning)
		if child.trace != nil {
			if err := child.trace.prepare(step); err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			ctx = context.WithValue(ctx, taskChangesKey{}, &child.trace.changes)
		}
		stepCtx := ctx
		var prepared core.PrepareStepResult
		var err error
		if setup.PrepareStep != nil {
			step.Tools = child.PromptTools(setup.Tools)
			step.DisableHandoff = child.disableHandoff
			stepCtx, prepared, err = setup.PrepareStep(ctx, step)
		}
		if err == nil {
			entry.inputMu.Lock()
			m.mu.Lock()
			before := len(entry.info.Unconsumed)
			if step.StepNumber == 0 {
				entry.info.consume(entry.startRevision)
			}
			for _, msg := range step.Messages {
				if msg.Metadata != nil && msg.Metadata.TaskRevision != 0 {
					entry.info.consume(msg.Metadata.TaskRevision)
				}
			}
			if step.StepNumber == 0 || len(entry.info.Unconsumed) < before {
				entry.evidenceStep = len(step.Steps)
			}
			m.mu.Unlock()
			entry.inputMu.Unlock()
		}
		if stepCtx == nil {
			stepCtx = ctx
		} else if InPlanMode(stepCtx) != planning {
			stepCtx = WithPlanMode(stepCtx, planning)
		}
		if prepared.Model == nil {
			prepared.Model = setup.Model
		}
		if prepared.Tools == nil {
			prepared.Tools = setup.Tools
		}
		prepared.Tools = child.PromptTools(prepared.Tools)
		prepared.DisableHandoff = prepared.DisableHandoff || child.disableHandoff
		if script != nil {
			prepared.ReasoningEffort = new(model.ReasoningEffort(setup.Effort))
		}
		if withReport {
			if prepared.ActiveTools != nil {
				prepared.ActiveTools = append(slices.Clone(prepared.ActiveTools), report.Info().Name)
			}
			prepared.DisableAllTools = false
		}
		return stepCtx, prepared, err
	}}
	if spec.verification {
		call.CodeMode = &core.CodeMode{FinalTool: verificationToolName}
	}
	if setup.CaptureInput != nil {
		call.CaptureInput = func(ctx context.Context, input model.Message) (json.RawMessage, error) {
			if input.Metadata != nil && input.Metadata.PlanMode != nil {
				ctx = WithPlanMode(ctx, *input.Metadata.PlanMode)
			}
			m.mu.Lock()
			capture := setup.CaptureInput
			m.mu.Unlock()
			if capture == nil {
				return nil, nil
			}
			return capture(ctx, input)
		}
	}
	// A trace replaces this reset callback when live previews are enabled.
	call.OnStreamReset = func() error { return nil }
	if setup.OnRetry != nil {
		call.OnRetry = func(err *core.ProviderError, delay time.Duration) {
			if setup.OnRetry != nil {
				setup.OnRetry(lifetime, err, delay)
			}
		}
	}
	if child.trace != nil && setup.MaxRetries != nil && *setup.MaxRetries > 0 {
		child.trace.observeRetries(&call, *setup.MaxRetries)
	}
	if spec.script == nil && setup.Effort != "" {
		call.ProviderOptions.ReasoningEffort = new(model.ReasoningEffort(setup.Effort))
	}
	child.observe(&call)
	if spec.script != nil {
		call.Steer = func() []model.Message {
			if mail := child.takeMail(); mail != "" {
				return []model.Message{model.NewUserMessage(mail)}
			}
			return nil
		}
	}
	if spec.Role == "general" || spec.script != nil {
		call.BeforeFinish = child.join
	}
	input := call
	if spec.script != nil && spec.script.reply != nil {
		input.BeforeFinish = requireSubagentReply(call.BeforeFinish)
	}
	entry.configure = func(next TaskSpec, config TaskSetup) error {
		allowed, err := s.subagentPermissions(next, config)
		if err != nil {
			return err
		}
		entry.spec = next
		applySettings = func() {
			setup = config
			child.options.AllowedTools = allowed
			if next.script.reply != nil {
				child.options.AllowedTools = append(slices.Clone(allowed), "reply")
			}
			if child.trace != nil {
				child.trace.identity.Model, child.trace.identity.ReasoningEffort = config.ModelName, config.Effort
			}
		}
		entry.info.applyTaskSettings(next, config, allowed)
		return nil
	}
	input.Prompt = spec.Message
	if priorEntry != nil {
		input.Messages = priorEntry.history
	} else if spec.Fork && s.options.History != nil {
		input.Messages = s.options.History()
		if spec.script != nil {
			input.Messages = slices.Clone(input.Messages[:prompt.ActiveTurn(input.Messages)])
			for i, msg := range input.Messages {
				if msg.Metadata != nil && len(msg.Metadata.Subagents) > 0 {
					copy := *msg.Metadata
					copy.Subagents = nil
					input.Messages[i].Metadata = &copy
				}
			}
		}
	}
	brief := spec.Message
	if spec.verification {
		brief = "Independently check the request, work and evidence."
	}
	if err := child.trace.begin("started", brief); err != nil {
		return TaskInfo{}, errors.Join(err, conversation.Close(context.WithoutCancel(ctx)))
	}
	entry.inputMu.Lock()
	defer entry.inputMu.Unlock()
	run, err := conversation.Start(WithPlanMode(lifetime, InPlanMode(ctx)), input)
	if err != nil {
		return TaskInfo{}, errors.Join(err, child.trace.finish("failed", err.Error()), conversation.Close(context.WithoutCancel(ctx)))
	}
	info.Status = "running"
	m.mu.Lock()
	entry.child, entry.session, entry.run, entry.info, entry.call = child, conversation, run, info, call
	entry.dirty = spec.script != nil
	m.mu.Unlock()
	ready = true
	startErr := errors.Join(s.registerWait(ctx, entry, info), s.publish(info))
	go s.finish(entry, run)
	return info, startErr
}

func (spec TaskSpec) disableHandoff() bool {
	return spec.verification || spec.script != nil && spec.script.tools != nil && !slices.Contains(spec.script.tools, "handoff")
}

// PromptDefinitions measures the declarations actually exposed to the model.
// Pass the effective catalog returned by PromptTools.
func (s *TaskScope) PromptDefinitions(items []Tool) []core.ToolInfo {
	handoff := true
	if s != nil && s.parent != nil {
		s.manager.mu.Lock()
		handoff = !s.disableHandoff
		s.manager.mu.Unlock()
	}
	return core.ScriptDefinitions(items, handoff)
}

// PromptTools returns the same grant, dynamic server tools and result tool
// that dispatch uses for this child step. A main conversation keeps its catalog.
func (s *TaskScope) PromptTools(items []Tool) []Tool {
	if s == nil || s.parent == nil {
		return items
	}
	s.manager.mu.Lock()
	allowed, extras := s.options.AllowedTools, s.extras
	s.manager.mu.Unlock()
	out := permittedTools(items, allowed)
	if len(extras) == 0 {
		return out
	}
	seen := make(map[string]bool, len(out))
	for _, item := range out {
		seen[item.Info().Name] = true
	}
	for _, item := range extras {
		name := item.Info().Name
		if !seen[name] {
			seen[name] = true
			out = append(out, item)
		}
	}
	return out
}

func permittedTools(items []Tool, allowed []string) []Tool {
	out := make([]Tool, 0, len(items))
	for _, tool := range items {
		if tool != nil && slices.Contains(allowed, tool.Info().Name) {
			out = append(out, tool)
		}
	}
	return out
}

func toolNames(items []Tool) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Info().Name)
	}
	return out
}

func validateTaskSpec(spec TaskSpec) error {
	if spec.script != nil {
		if spec.Name == "" || spec.Name == "main" || strings.TrimSpace(spec.Name) != spec.Name || strings.Contains(spec.Name, "/") {
			return errors.New("name must be nonblank, without slashes or surrounding spaces. The name main is reserved")
		}
	} else if !taskNameValid(spec.Name) {
		return errs.New(errs.CodeInvalidArgument, "task_name must match ^[a-z0-9_]{1,100}$; use repo_survey, not repo-survey. No task was started")
	}
	if strings.TrimSpace(spec.Role) == "" {
		return errs.New(errs.CodeInvalidArgument, "role must be a non-empty host-supported role; consult the host's available roles. No task was started")
	}
	if strings.TrimSpace(spec.Message) == "" {
		if spec.script != nil {
			return errs.New(errs.CodeInvalidArgument, "task must contain a nonblank brief")
		}
		return errs.New(errs.CodeInvalidArgument, "message must contain a complete, non-blank task brief. No task was started")
	}
	if spec.ResumeSessionID != "" && (strings.TrimSpace(spec.ResumeSessionID) == "" || len(spec.ResumeSessionID) > 4096) {
		return errs.New(errs.CodeInvalidArgument, "resume_session_id must be non-blank and at most 4096 bytes")
	}
	return nil
}

func taskNameValid(name string) bool {
	if len(name) == 0 || len(name) > 100 {
		return false
	}
	for _, c := range name {
		valid := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
		if !valid {
			return false
		}
	}
	return true
}

func (s *TaskScope) finish(entry *taskEntry, run *core.Run) {
	result, err := run.Wait(context.Background())
	entry.inputMu.Lock()
	defer entry.inputMu.Unlock()
	m := s.manager
	m.mu.Lock()
	info := entry.info
	m.mu.Unlock()
	info.Status, info.Result, info.Error, info.paged = "completed", "", "", false
	if err != nil {
		info.Status, info.Error = "failed", err.Error()
		if errors.Is(err, context.Canceled) {
			info.Status = "cancelled"
		}
	}
	raw := ""
	if result != nil {
		if entry.spec.verification {
			raw = verificationResult(result)
			info.Result = raw
			if err == nil && raw == "" {
				info.Status, info.Error = "failed", "independent verification returned no valid verdict"
			}
		} else {
			raw = result.Response.Content.Text()
			paged, saveErr := core.PageOutput(s.lifetime, raw)
			if saveErr != nil {
				info.Status, info.Error = "failed", saveErr.Error()
			} else {
				info.paged = paged != info.Result
				info.Result = paged
			}
		}
	}
	if spec := entry.spec.script; spec != nil {
		if spec.once {
			info.Archived, spec.once = true, false
		}
		if spec.reply != nil {
			if info.Status == "completed" {
				info.Structured = spec.reply.value
				if info.Structured == nil {
					info.Status, info.Error = "failed", "subagent finished without a valid reply"
				} else {
					raw, info.Result = string(info.Structured), string(info.Structured)
				}
			}
			spec.reply = nil
			m.mu.Lock()
			entry.child.extras = slices.DeleteFunc(slices.Clone(entry.child.extras), func(t Tool) bool { return t.Info().Name == "reply" })
			m.mu.Unlock()
			info.Tools = slices.DeleteFunc(slices.Clone(info.Tools), func(name string) bool { return name == "reply" })
		}
	}
	if !entry.spec.verification {
		info.finishReport(s.lifetime, raw)
		if result != nil && len(info.Acceptance) > 0 {
			for _, step := range result.Steps[min(entry.evidenceStep, len(result.Steps)):] {
				info.Report.Observations = append(info.Report.Observations, ObservedChecks(step.Messages)...)
			}
		}
	}
	text := info.Result
	if info.Error != "" {
		text = info.Error
	}
	publishErr := errors.Join(s.finishWaits(entry, info, raw), s.publish(info), entry.child.trace.finish(info.Status, text))
	m.mu.Lock()
	info.Archived = info.Archived || entry.info.Archived
	entry.info, entry.publishErr = info, publishErr
	if entry.spec.script != nil {
		entry.dirty = true
		entry.history = entry.session.Messages()
	}
	if m.tasks[info.ID] == entry && !entry.spec.verification && !entry.quiet {
		if entry.spec.script == nil {
			s.notifyLocked(info)
		} else {
			for to := range entry.reports {
				to.notifyLocked(info)
			}
		}
	}
	entry.reports = nil
	<-m.slots
	close(entry.done)
	for _, w := range entry.waiters {
		close(w.done)
	}
	entry.waiters = nil
	select {
	case s.wake <- struct{}{}:
	default:
	}
	m.mu.Unlock()
}

func (s *TaskScope) publish(info TaskInfo) error {
	if s.options.Publish == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.lifetime), 5*time.Second)
	defer cancel()
	return s.options.Publish(ctx, info)
}

func (s *TaskScope) lookupLocked(target string) *taskEntry {
	if entry := s.manager.tasks[target]; entry != nil && entry.parent == s.id {
		return entry
	}
	var archived *taskEntry
	for _, entry := range s.manager.tasks {
		if entry.parent == s.id && (entry.info.Name == target || entry.info.Path == target) {
			if !entry.info.Archived {
				return entry
			}
			if archived == nil || entry.info.ID > archived.info.ID {
				archived = entry
			}
		}
	}
	return archived
}

func (s *TaskScope) Send(ctx context.Context, target, text string, follow bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(text) == 0 {
		return errs.Wrap(errs.CodeConflict, "message must be nonempty", errs.ErrConflict)
	}
	m := s.manager
	m.mu.Lock()
	if !follow && s.parent != nil && (target == s.parent.path || target == "parent") {
		self := m.tasks[s.id]
		if self == nil {
			m.mu.Unlock()
			return errs.ErrNotFound
		}
		info := self.info
		info.Status, info.Result, info.paged = "message", text, false
		s.parent.notifyLocked(info)
		m.mu.Unlock()
		return s.trace.message("reply", s.path, text, false)
	}
	entry := s.lookupLocked(target)
	if entry == nil && s.parent != nil && !follow && strings.HasPrefix(target, "/root/") {
		entry = s.parent.lookupLocked(target)
	}
	if entry == nil {
		m.mu.Unlock()
		return errs.ErrNotFound
	}
	m.mu.Unlock()
	entry.inputMu.Lock()
	defer entry.inputMu.Unlock()
	m.mu.Lock()
	if m.tasks[entry.info.ID] != entry {
		m.mu.Unlock()
		return errs.ErrNotFound
	}
	info := entry.info
	if _, script := ctx.Value(subagentCallKey{}).(string); script {
		follow = info.Status != "running"
	}
	if entry.run == nil || entry.spec.verification || entry.child == s {
		m.mu.Unlock()
		return errs.ErrBusy
	}
	m.mu.Unlock()
	in, _ := ctx.Value(instructionKey{}).(taskInstruction)
	a, err := taskAssignment(ctx, in, text, info.Acceptance, s.options.ResolveSource)
	if err != nil {
		return err
	}
	next := info
	next.Archived = false
	text, err = next.revise(a)
	if err != nil {
		return err
	}
	if entry.parent == s.id && len(next.Acceptance) != 0 {
		next.priorChecks = priorChecks(s.options.History)
	}
	m.mu.Lock()
	if m.tasks[info.ID] != entry {
		m.mu.Unlock()
		return errs.ErrNotFound
	}
	if entry.info.Report != info.Report {
		m.mu.Unlock()
		return errs.ErrConflict
	}
	kind := "message"
	if follow {
		kind = "followup"
	}
	if info.Status == "running" {
		run := entry.run
		m.mu.Unlock()
		input := model.NewUserMessage(text)
		input.Metadata = &model.MessageMetadata{PlanMode: new(InPlanMode(ctx)), TaskRevision: next.ReceivedRevision}
		var err error
		if follow {
			err = run.FollowUp(input)
		} else {
			err = run.Steer(input)
		}
		if err != nil {
			return err
		}
		m.mu.Lock()
		entry.info = next
		m.mu.Unlock()
		if err := s.registerWait(ctx, entry, next); err != nil {
			return err
		}
		if err := entry.child.trace.message(kind, s.path, text, follow); err != nil {
			return err
		}
		if s.parent != nil && entry.child.parent != s {
			return s.trace.message("sent", info.Path, text, false)
		}
		return nil
	}
	if !follow || info.Status == "starting" {
		m.mu.Unlock()
		if info.Status == "starting" {
			return errs.Wrap(errs.CodeConflict, "the target is still starting. Send the message once it is running", errs.ErrConflict)
		}
		return errs.Wrap(errs.CodeConflict, "the target has finished. Use followup_task for another turn", errs.ErrConflict)
	}
	select {
	case m.slots <- struct{}{}:
	default:
		m.mu.Unlock()
		return errs.ErrBusy
	}
	call := entry.call
	call.Prompt = text
	entry.info.Status = "starting"
	m.mu.Unlock()
	var run *core.Run
	err = entry.child.trace.begin(kind, text)
	if err == nil {
		run, err = entry.session.Start(WithPlanMode(entry.child.lifetime, InPlanMode(ctx)), call)
		if err != nil {
			err = errors.Join(err, entry.child.trace.finish("failed", err.Error()))
		}
	}
	m.mu.Lock()
	if err != nil {
		entry.info = info
		m.mu.Unlock()
		<-m.slots
		return err
	}
	s.consumeLocked(info.ID)
	entry.run, entry.done = run, make(chan struct{})
	entry.startRevision = next.ReceivedRevision
	entry.info = next
	entry.info.Status, entry.info.Result, entry.info.Error, entry.info.paged = "running", "", "", false
	entry.info.Structured = nil
	entry.dirty, entry.quiet = entry.spec.script != nil, false
	m.mu.Unlock()
	waitErr := s.registerWait(ctx, entry, next)
	go s.finish(entry, run)
	return waitErr
}

func (s *TaskScope) Wait(ctx context.Context, target string, timeout time.Duration) (TaskInfo, error) {
	if timeout <= 0 {
		timeout = core.ToolLimitsFrom(ctx).TaskWait
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	m := s.manager
	m.mu.Lock()
	if target == "" {
		defer m.mu.Unlock()
		for len(s.mail) == 0 {
			if !s.runningLocked() {
				return TaskInfo{}, errs.ErrNotFound
			}
			m.mu.Unlock()
			select {
			case <-wait.Done():
				m.mu.Lock()
				return TaskInfo{}, wait.Err()
			case <-s.wake:
			}
			m.mu.Lock()
		}
		next := s.mail[0]
		s.mail = s.mail[1:]
		return next, nil
	}
	entry := s.lookupLocked(target)
	if entry == nil {
		m.mu.Unlock()
		return TaskInfo{}, errs.ErrNotFound
	}
	done := entry.done
	m.mu.Unlock()
	select {
	case <-wait.Done():
		return TaskInfo{}, wait.Err()
	case <-done:
		m.mu.Lock()
		defer m.mu.Unlock()
		if entry.done != done || entry.info.Status == "starting" || m.tasks[entry.info.ID] != entry {
			return TaskInfo{}, errs.ErrConflict
		}
		s.consumeLocked(entry.info.ID)
		return entry.info, entry.publishErr
	}
}

func (s *TaskScope) Interrupt(ctx context.Context, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m := s.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := s.lookupLocked(target)
	if entry == nil {
		return errs.ErrNotFound
	}
	if entry.run == nil {
		return errs.ErrBusy
	}
	entry.run.Cancel()
	return nil
}

func (s *TaskScope) List(ctx context.Context) ([]TaskInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m := s.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	items := []TaskInfo{}
	for _, entry := range m.tasks {
		if entry.parent == s.id {
			items = append(items, entry.info)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (s *TaskScope) CloseTask(ctx context.Context, target string) error {
	m := s.manager
	m.mu.Lock()
	entry := s.lookupLocked(target)
	if entry == nil {
		m.mu.Unlock()
		return errs.ErrNotFound
	}
	if entry.child == nil && entry.info.Status != "starting" && entry.spec.script != nil {
		delete(m.tasks, entry.info.ID)
		m.mu.Unlock()
		return nil
	}
	if entry.child == nil || entry.info.Status == "starting" {
		m.mu.Unlock()
		return errs.ErrBusy
	}
	delete(m.tasks, entry.info.ID)
	select {
	case s.wake <- struct{}{}:
	default:
	}
	s.consumeLocked(entry.info.ID)
	m.mu.Unlock()
	entry.child.cancel()
	err := errors.Join(entry.session.Close(ctx), entry.child.Close(ctx))
	select {
	case <-entry.done:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

func (s *TaskScope) Close(ctx context.Context) error {
	s.cancel()
	items, err := s.List(ctx)
	for _, item := range items {
		if closeErr := s.CloseTask(ctx, item.ID); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close %s: %w", item.Name, closeErr))
		}
	}
	return err
}
