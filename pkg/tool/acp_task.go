package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/util/errs"
	"clara/pkg/util/id"
)

// ACPTaskBackend exposes configured ACP Agents as subagent tasks.
type ACPTaskBackend struct {
	Event         func(context.Context, TaskEvent) error
	Agents        map[string]core.ACPExternalConfig
	MaxConcurrent int
	sem           chan struct{}

	mu    sync.Mutex
	tasks map[string]*externalTask
	names map[string]*externalTask
}

type externalTask struct {
	trace   *taskTrace
	info    TaskInfo
	agent   *core.ACPExternal
	session acpsdk.SessionId
	run     bool
	mode    prompt.Mode
	pending []externalInput
	done    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	closed  bool
}

type externalInput struct {
	text string
	mode prompt.Mode
}

func newExternalInput(ctx context.Context, text string) externalInput {
	mode := prompt.Execute
	if InPlanMode(ctx) {
		mode = prompt.Plan
	}
	return externalInput{text: text, mode: mode}
}

func (in externalInput) prompt(previous prompt.Mode) string {
	if in.mode == previous {
		return in.text
	}
	policy := prompt.System(prompt.Config{Mode: in.mode, Subagent: true, Overrides: map[string]string{"base": ""}})
	return policy + "\n\n" + in.text
}

// ListACPSessions discovers persisted sessions for a configured external role in its working directory.
func ListACPSessions(backend *ACPTaskBackend) Tool {
	type input struct {
		Role   string  `json:"role"`
		Cursor *string `json:"cursor,omitempty"`
	}
	return Func(Definition{
		Name:        "list_acp_sessions",
		Description: "List one page of existing ACP sessions for a configured external role in this working directory. Pass nextCursor as cursor for the next page. To continue a session, use its sessionId as resume_session_id with the same role.",
		InputSchema: json.RawMessage(`{
			"type":"object",
			"properties":{"role":{"type":"string","minLength":1,"maxLength":4096},"cursor":{"type":"string","minLength":1,"maxLength":4096}},
			"required":["role"],
			"additionalProperties":false
		}`),
		Effects: []Effect{EffectState},
		Timeout: 30 * time.Second,
	}, func(ctx context.Context, args input) (Result, error) {
		page, err := backend.listSessions(ctx, args.Role, args.Cursor)
		if err != nil {
			return Result{}, err
		}
		result, err := taskResult(page, nil)
		if len(result.Content) > 128<<10 {
			return Result{}, errs.New(errs.CodeLimit, "external ACP session page exceeds 128 KiB")
		}
		return result, err
	})
}

// NewACPTaskBackend creates an ACP task backend for one trusted host scope.
func NewACPTaskBackend(agents map[string]core.ACPExternalConfig, maxConcurrent int) *ACPTaskBackend {
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	return &ACPTaskBackend{
		Agents: maps.Clone(agents), MaxConcurrent: maxConcurrent,
		sem:   make(chan struct{}, min(maxConcurrent, 32)),
		tasks: map[string]*externalTask{}, names: map[string]*externalTask{},
	}
}

func (b *ACPTaskBackend) Spawn(ctx context.Context, request TaskSpec) (TaskInfo, error) {
	if strings.TrimSpace(request.Name) == "" || strings.TrimSpace(request.Message) == "" || request.Fork || request.Model != "" || request.Reasoning != "" {
		return TaskInfo{}, errs.New(errs.CodeInvalidArgument, "invalid external task or unsupported model or history override")
	}
	if len(request.Message) > 256<<10 {
		return TaskInfo{}, errs.New(errs.CodeLimit, "external task brief is too large")
	}
	if err := validateTaskSpec(request); err != nil {
		return TaskInfo{}, err
	}
	config, ok := b.Agents[request.Role]
	if !ok {
		return TaskInfo{}, fmt.Errorf("acp: no external Agent configured for role %q", request.Role)
	}
	select {
	case b.sem <- struct{}{}:
	default:
		return TaskInfo{}, errors.New("acp: external Agent concurrency limit reached")
	}
	release := true
	defer func() {
		if release {
			<-b.sem
		}
	}()
	agent, err := core.ConnectACPExternal(ctx, config)
	if err != nil {
		return TaskInfo{}, err
	}
	cwd, err := externalACPCwd(config)
	if err != nil {
		return TaskInfo{}, errors.Join(err, agent.Close(context.WithoutCancel(ctx), ""))
	}
	sessionID := acpsdk.SessionId(request.ResumeSessionID)
	if sessionID == "" {
		sessionID, err = agent.NewSession(ctx, cwd)
	} else {
		_, err = agent.ResumeSession(ctx, acpsdk.ResumeSessionRequest{
			SessionId: sessionID, Cwd: cwd, McpServers: []acpsdk.McpServer{},
		})
	}
	if err != nil {
		return TaskInfo{}, errors.Join(err, agent.Close(context.WithoutCancel(ctx), ""))
	}
	lifetime, stop := context.WithCancel(context.WithoutCancel(ctx))
	entry := &externalTask{ctx: lifetime, cancel: stop,
		info: TaskInfo{
			ID: id.New("acp"), Name: request.Name, DisplayName: request.DisplayName, Role: request.Role,
			Status: "running",
		},
		agent: agent, session: sessionID, run: true, done: make(chan struct{}),
	}
	entry.trace = newTaskTrace(lifetime, b.Event, entry.info, "/root")
	if entry.trace != nil {
		entry.trace.identity.Path = "/root/" + request.Name
	}
	// Hosts that do not supply a mode keep their original prompt.
	if ctx.Value(planModeKey{}) == nil {
		entry.mode = prompt.Execute
	}
	b.mu.Lock()
	if len(b.tasks) >= 256 || b.names[request.Name] != nil {
		b.mu.Unlock()
		stop()
		return TaskInfo{}, errors.Join(errs.ErrConflict, agent.Close(context.WithoutCancel(ctx), sessionID))
	}
	b.tasks[entry.info.ID] = entry
	b.names[request.Name] = entry
	b.mu.Unlock()
	release = false
	info := entry.info
	go b.execute(entry, newExternalInput(ctx, request.Message))
	return info, nil
}

func (b *ACPTaskBackend) listSessions(ctx context.Context, role string, cursor *string) (acpsdk.ListSessionsResponse, error) {
	config, ok := b.Agents[role]
	if !ok {
		return acpsdk.ListSessionsResponse{}, fmt.Errorf("acp: no external Agent configured for role %q", role)
	}
	cwd, err := externalACPCwd(config)
	if err != nil {
		return acpsdk.ListSessionsResponse{}, err
	}
	select {
	case b.sem <- struct{}{}:
		defer func() { <-b.sem }()
	default:
		return acpsdk.ListSessionsResponse{}, errs.ErrBusy
	}
	agent, err := core.ConnectACPExternal(ctx, config)
	if err != nil {
		return acpsdk.ListSessionsResponse{}, err
	}
	page, err := agent.ListSessions(ctx, acpsdk.ListSessionsRequest{Cwd: &cwd, Cursor: cursor})
	if err := errors.Join(err, agent.Close(context.WithoutCancel(ctx), "")); err != nil {
		return acpsdk.ListSessionsResponse{}, err
	}
	page.Meta = nil
	for i := range page.Sessions {
		page.Sessions[i].Meta = nil
		page.Sessions[i].AdditionalDirectories = nil
	}
	return page, nil
}

func externalACPCwd(config core.ACPExternalConfig) (string, error) {
	if config.Cwd != "" {
		return config.Cwd, nil
	}
	return os.Getwd()
}

func (entry *externalTask) prompt(input externalInput) (string, string, error) {
	kind := "started"
	var observe func(acpsdk.SessionUpdate) error
	if t := entry.trace; t != nil {
		if t.round.Load() > 0 {
			kind = "followup"
		}
		if err := t.begin(kind, input.text); err != nil {
			return "failed", "", err
		}
		observe = t.acpUpdate
	}
	text, stop, err := entry.agent.PromptWithUpdates(entry.ctx, entry.session, input.prompt(entry.mode), observe)
	status := "completed"
	switch {
	case entry.ctx.Err() != nil || stop == acpsdk.StopReasonCancelled:
		status = "cancelled"
	case err != nil:
		status = "failed"
	case stop != acpsdk.StopReasonEndTurn:
		status, err = "failed", errors.New(string(stop))
	}
	detail := text
	if err != nil {
		detail = err.Error()
	}
	if recordErr := entry.trace.finish(status, detail); recordErr != nil {
		return "failed", text, errors.Join(err, recordErr)
	}
	return status, text, err
}

func (b *ACPTaskBackend) execute(entry *externalTask, input externalInput) {
	for {
		status, text, err := entry.prompt(input)
		b.mu.Lock()
		entry.info.Status, entry.info.Result, entry.info.Error = status, text, ""
		entry.mode = ""
		if err != nil {
			entry.info.Error = err.Error()
		}
		if status == "completed" {
			entry.mode = input.mode
		}
		if entry.info.Status == "completed" && len(entry.pending) > 0 && !entry.closed {
			input = entry.pending[0]
			entry.pending = entry.pending[1:]
			entry.info.Status = "running"
			b.mu.Unlock()
			continue
		}
		entry.run = false
		entry.pending = nil
		<-b.sem
		close(entry.done)
		b.mu.Unlock()
		return
	}
}

func (b *ACPTaskBackend) Send(ctx context.Context, target, text string, follow bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(text) > 256<<10 {
		return errs.New(errs.CodeLimit, "external message is too large")
	}
	entry := b.lookup(target)
	if entry == nil {
		return errs.ErrNotFound
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry.closed {
		return errs.ErrConflict
	}
	input := newExternalInput(ctx, text)
	if entry.run {
		if !follow {
			return errs.ErrUnsupported
		}
		if len(entry.pending) >= 32 {
			return errs.New(errs.CodeLimit, "external message queue is full")
		}
		entry.pending = append(entry.pending, input)
		return nil
	}
	if !follow {
		return errs.ErrConflict
	}
	select {
	case b.sem <- struct{}{}:
	default:
		return errs.ErrBusy
	}
	entry.run = true
	entry.info.Status = "running"
	entry.done = make(chan struct{})
	go b.execute(entry, input)
	return nil
}

func (b *ACPTaskBackend) Wait(ctx context.Context, target string, timeout time.Duration) (TaskInfo, error) {
	entry := b.lookup(target)
	if entry == nil {
		return TaskInfo{}, errors.New("acp: target not found")
	}
	b.mu.Lock()
	done := entry.done
	info := entry.info
	running := entry.run
	b.mu.Unlock()
	if done == nil || !running {
		return info, nil
	}
	if timeout <= 0 || timeout > 10*time.Minute {
		timeout = 10 * time.Minute
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return info, ctx.Err()
	case <-timer.C:
		return info, errors.New("acp: wait timed out")
	case <-done:
		b.mu.Lock()
		info = entry.info
		b.mu.Unlock()
		return info, nil
	}
}

func (b *ACPTaskBackend) Interrupt(ctx context.Context, target string) error {
	entry := b.lookup(target)
	if entry == nil {
		return errors.New("acp: target not found")
	}
	return entry.agent.Cancel(ctx, entry.session)
}

func (b *ACPTaskBackend) List(context.Context) ([]TaskInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]TaskInfo, 0, len(b.tasks))
	for _, entry := range b.tasks {
		out = append(out, entry.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (b *ACPTaskBackend) CloseTask(ctx context.Context, target string) error {
	entry := b.lookup(target)
	if entry == nil {
		return errors.New("acp: target not found")
	}
	b.mu.Lock()
	delete(b.tasks, entry.info.ID)
	delete(b.names, entry.info.Name)
	entry.closed = true
	entry.cancel()
	done := entry.done
	b.mu.Unlock()
	err := entry.agent.Close(ctx, entry.session)
	select {
	case <-done:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

func (b *ACPTaskBackend) lookup(target string) *externalTask {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry := b.tasks[target]; entry != nil {
		return entry
	}
	return b.names[target]
}

var _ TaskBackend = (*ACPTaskBackend)(nil)

func (t *taskTrace) acpUpdate(update acpsdk.SessionUpdate) error {
	if c := update.AgentMessageChunk; c != nil && c.Content.Text != nil {
		return t.delta(c.Content.Text.Text)
	}
	if c := update.ToolCall; c != nil {
		var input []byte
		if c.RawInput != nil {
			input, _ = json.Marshal(c.RawInput)
		}
		return t.record("tool", string(input), c.Title, string(c.ToolCallId))
	}
	c := update.ToolCallUpdate
	if c == nil || c.Status == nil || *c.Status != acpsdk.ToolCallStatusCompleted && *c.Status != acpsdk.ToolCallStatusFailed {
		return nil
	}
	var out strings.Builder
	for _, part := range c.Content {
		if part.Content != nil && part.Content.Content.Text != nil {
			out.WriteString(part.Content.Content.Text.Text)
		}
	}
	if out.Len() == 0 && c.RawOutput != nil {
		raw, _ := json.Marshal(c.RawOutput)
		out.Write(raw)
	}
	kind := "result"
	if *c.Status == acpsdk.ToolCallStatusFailed {
		kind = "error"
	}
	return t.record(kind, out.String(), "", string(c.ToolCallId))
}
