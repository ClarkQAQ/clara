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
	Name      string `json:"task_name"`
	Role      string `json:"role"`
	Message   string `json:"message"`
	Model     string `json:"model,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	Fork      bool   `json:"fork_history,omitempty"`
	// ResumeSessionID identifies an existing session for a configured external ACP role.
	ResumeSessionID string `json:"resume_session_id,omitempty"`
}

type TaskInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	Status string `json:"status"`
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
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
	MaxRetries *int
	OnRetry    func(context.Context, *core.ProviderError, time.Duration)
	Model      model.LanguageModel
	Tools      []Tool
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

type ScopeOptions struct {
	AllowedTools []string
	History      func() []model.Message
	Authorize    core.ToolAuthorizer
	Publish      func(context.Context, TaskInfo) error
}

type TaskScope struct {
	manager  *TaskManager
	lifetime context.Context
	cancel   context.CancelFunc
	id       string
	depth    int
	options  ScopeOptions
}

type taskEntry struct {
	parent     string
	info       TaskInfo
	child      *TaskScope
	session    *core.Session
	run        *core.Run
	done       chan struct{}
	call       core.AgentStreamCall
	publishErr error
}

func NewTaskManager(build TaskFactory, concurrency, depth int) *TaskManager {
	if concurrency <= 0 {
		concurrency = 4
	}
	if depth <= 0 {
		depth = 3
	}
	return &TaskManager{build: build, maxDepth: min(depth, 16), slots: make(chan struct{}, min(concurrency, 32)), tasks: map[string]*taskEntry{}}
}

func (m *TaskManager) Scope(ctx context.Context, parent string, options ScopeOptions) *TaskScope {
	lifetime, cancel := context.WithCancel(ctx)
	options.AllowedTools = slices.Clone(options.AllowedTools)
	if parent == "" {
		parent = id.New("scope")
	}
	return &TaskScope{manager: m, lifetime: lifetime, cancel: cancel, id: parent, options: options}
}

func (s *TaskScope) Spawn(ctx context.Context, spec TaskSpec) (TaskInfo, error) {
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
	m := s.manager
	if m.build == nil {
		return TaskInfo{}, errs.ErrUnsupported
	}
	m.mu.Lock()
	if s.lookupLocked(spec.Name) != nil {
		m.mu.Unlock()
		return TaskInfo{}, errs.New(errs.CodeConflict, "task_name is already in use; reuse its returned id with followup_task, or choose a different task_name")
	}
	if len(m.tasks) >= 256 {
		m.mu.Unlock()
		return TaskInfo{}, errs.New(errs.CodeLimit, "task registry is full; close finished tasks before spawning another")
	}
	select {
	case m.slots <- struct{}{}:
	default:
		m.mu.Unlock()
		return TaskInfo{}, errs.New(errs.CodeBusy, "all child agent slots are occupied; wait_agent for an existing task before spawning another")
	}
	info := TaskInfo{ID: id.New("task"), Name: spec.Name, Role: spec.Role, Status: "starting"}
	entry := &taskEntry{parent: s.id, info: info, done: make(chan struct{})}
	m.tasks[info.ID] = entry
	m.mu.Unlock()

	lifetime, cancel := context.WithCancel(s.lifetime)
	child := &TaskScope{manager: m, lifetime: lifetime, cancel: cancel, id: info.ID, depth: s.depth + 1, options: s.options}
	ready := false
	defer func() {
		if !ready {
			cancel()
			m.mu.Lock()
			delete(m.tasks, info.ID)
			close(entry.done)
			m.mu.Unlock()
			<-m.slots
		}
	}()
	setup, err := m.build(ctx, spec, child)
	if err != nil {
		return TaskInfo{}, err
	}
	if setup.Model == nil {
		return TaskInfo{}, errs.New(errs.CodeInvalidArgument, "task factory returned no model")
	}
	initial := s.filter(setup.Tools)
	child.options.AllowedTools = toolNames(initial)
	for _, name := range setup.DynamicToolNames {
		if slices.Contains(s.options.AllowedTools, name) && !slices.Contains(child.options.AllowedTools, name) {
			child.options.AllowedTools = append(child.options.AllowedTools, name)
		}
	}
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
	var planning bool
	call := core.AgentStreamCall{AuthorizeTool: authorize, PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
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
		if setup.PrepareStep == nil {
			return ctx, core.PrepareStepResult{}, nil
		}
		stepCtx, prepared, err := setup.PrepareStep(ctx, step)
		if stepCtx == nil {
			stepCtx = ctx
		} else if InPlanMode(stepCtx) != planning {
			stepCtx = WithPlanMode(stepCtx, planning)
		}
		if prepared.Tools != nil {
			prepared.Tools = child.filter(prepared.Tools)
		}
		return stepCtx, prepared, err
	}}
	if setup.CaptureInput != nil {
		call.CaptureInput = func(ctx context.Context, input model.Message) (json.RawMessage, error) {
			if input.Metadata != nil && input.Metadata.PlanMode != nil {
				ctx = WithPlanMode(ctx, *input.Metadata.PlanMode)
			}
			return setup.CaptureInput(ctx, input)
		}
	}
	// Local tasks publish only their final result, so a retry can discard partial output.
	call.OnStreamReset = func() error { return nil }
	if setup.OnRetry != nil {
		call.OnRetry = func(err *core.ProviderError, delay time.Duration) {
			setup.OnRetry(lifetime, err, delay)
		}
	}
	if spec.Reasoning != "" {
		effort := model.ReasoningEffort(spec.Reasoning)
		call.ProviderOptions.ReasoningEffort = &effort
	}
	input := call
	input.Prompt = spec.Message
	if spec.Fork && s.options.History != nil {
		input.Messages = s.options.History()
	}
	run, err := conversation.Start(WithPlanMode(lifetime, InPlanMode(ctx)), input)
	if err != nil {
		return TaskInfo{}, errors.Join(err, conversation.Close(context.WithoutCancel(ctx)))
	}
	info.Status = "running"
	m.mu.Lock()
	entry.child, entry.session, entry.run, entry.info, entry.call = child, conversation, run, info, call
	m.mu.Unlock()
	ready = true
	startErr := s.publish(info)
	go s.finish(entry, run)
	return info, startErr
}

func (s *TaskScope) filter(items []Tool) []Tool {
	out := make([]Tool, 0, len(items))
	for _, tool := range items {
		if tool != nil && slices.Contains(s.options.AllowedTools, tool.Info().Name) {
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
	if !taskNameValid(spec.Name) {
		return errs.New(errs.CodeInvalidArgument, "task_name must match ^[a-z0-9_]{1,100}$; use repo_survey, not repo-survey. No task was started")
	}
	if strings.TrimSpace(spec.Role) == "" {
		return errs.New(errs.CodeInvalidArgument, "role must be a non-empty host-supported role; consult the host's available roles. No task was started")
	}
	if strings.TrimSpace(spec.Message) == "" {
		return errs.New(errs.CodeInvalidArgument, "message must contain a complete, non-blank task brief. No task was started")
	}
	if len(spec.Message) > 256<<10 {
		return errs.New(errs.CodeInvalidArgument, "message must be at most 262144 UTF-8 bytes (256 KiB). No task was started")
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
	m := s.manager
	m.mu.Lock()
	info := entry.info
	m.mu.Unlock()
	info.Status, info.Result, info.Error = "completed", "", ""
	if err != nil {
		info.Status, info.Error = "failed", err.Error()
		if errors.Is(err, context.Canceled) {
			info.Status = "cancelled"
		}
	}
	if result != nil {
		info.Result = result.Response.Content.Text()
		if len(info.Result) > 64<<10 {
			info.Result = strings.ToValidUTF8(info.Result[:64<<10], "") + "\n[result truncated]"
		}
	}
	publishErr := s.publish(info)
	m.mu.Lock()
	entry.info, entry.publishErr = info, publishErr
	<-m.slots
	close(entry.done)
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
	for _, entry := range s.manager.tasks {
		if entry.parent == s.id && (entry.info.ID == target || entry.info.Name == target) {
			return entry
		}
	}
	return nil
}

func (s *TaskScope) Send(ctx context.Context, target, text string, follow bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(text) == 0 || len(text) > 256<<10 {
		return errs.ErrConflict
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
	if entry.info.Status == "running" {
		input := model.NewUserMessage(text)
		input.Metadata = &model.MessageMetadata{PlanMode: new(InPlanMode(ctx))}
		if follow {
			return entry.run.FollowUp(input)
		}
		return entry.run.Steer(input)
	}
	if !follow {
		return errs.ErrConflict
	}
	select {
	case m.slots <- struct{}{}:
	default:
		return errs.ErrBusy
	}
	call := entry.call
	call.Prompt = text
	run, err := entry.session.Start(WithPlanMode(entry.child.lifetime, InPlanMode(ctx)), call)
	if err != nil {
		<-m.slots
		return err
	}
	entry.run, entry.done, entry.info.Status = run, make(chan struct{}), "running"
	go s.finish(entry, run)
	return nil
}

func (s *TaskScope) Wait(ctx context.Context, target string, timeout time.Duration) (TaskInfo, error) {
	if timeout <= 0 || timeout > 10*time.Minute {
		timeout = 10 * time.Minute
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	m := s.manager
	m.mu.Lock()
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
	if entry.child == nil {
		m.mu.Unlock()
		return errs.ErrBusy
	}
	delete(m.tasks, entry.info.ID)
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
