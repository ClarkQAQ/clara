package subagent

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

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/plan"
	"clara/pkg/util/errs"
	"clara/pkg/util/id"
	acpsdk "github.com/coder/acp-go-sdk"
)

// ACPBackend exposes configured ACP Agents as subagent tasks.
type ACPBackend struct {
	History       func() []model.Message
	ResolveSource SourceResolver
	Event         func(context.Context, Event) error
	Agents        map[string]core.ACPExternalConfig
	MaxConcurrent int
	sem           chan struct{}

	mu    sync.Mutex
	tasks map[string]*externalTask
	names map[string]*externalTask
}

type externalTask struct {
	trace           *taskTrace
	info            Info
	agent           *core.ACPExternal
	session         acpsdk.SessionId
	run             bool
	mode            prompt.Mode
	pending         []externalInput
	done            chan struct{}
	archiveOnFinish bool
	ctx             context.Context
	cancel          context.CancelFunc
	closed          bool
}

type externalInput struct {
	revision int64
	text     string
	mode     prompt.Mode
}

func newExternalInput(ctx context.Context, text string) externalInput {
	mode := prompt.Execute
	if plan.InMode(ctx) {
		mode = prompt.Plan
	}
	return externalInput{text: text, mode: mode}
}

func (in externalInput) prompt(previous prompt.Mode) string {
	if in.mode == previous {
		return in.text
	}
	policy := prompt.System(prompt.Config{
		Mode: in.mode, Subagent: true, Parameters: &prompt.Parameters{ExternalTools: true},
		Overrides: map[string]string{"base": ""},
	})
	return policy + "\n\n" + in.text
}

// NewACPBackend creates an ACP task backend for one trusted host scope.
func NewACPBackend(agents map[string]core.ACPExternalConfig, maxConcurrent int) *ACPBackend {
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	return &ACPBackend{
		Agents: maps.Clone(agents), MaxConcurrent: maxConcurrent,
		sem:   make(chan struct{}, maxConcurrent),
		tasks: map[string]*externalTask{}, names: map[string]*externalTask{},
	}
}

func (b *ACPBackend) Spawn(ctx context.Context, request Spec) (Info, error) {
	if err := validateTaskSpec(request); err != nil {
		return Info{}, err
	}
	if request.Fork || request.Model != "" || request.Reasoning != "" {
		return Info{}, errs.New(errs.CodeInvalidArgument, "external ACP roles do not support model, reasoning or fork_history=true. Omit these fields")
	}
	a, err := taskAssignment(ctx, taskInstruction{Sources: request.Sources}, request.Message, request.Acceptance, b.ResolveSource)
	if err != nil {
		return Info{}, err
	}
	a.Revision = 1
	config, ok := b.Agents[request.Role]
	if !ok {
		return Info{}, fmt.Errorf("acp: no external Agent configured for role %q", request.Role)
	}
	select {
	case b.sem <- struct{}{}:
	default:
		return Info{}, errors.New("acp: external Agent concurrency limit reached")
	}
	release := true
	defer func() {
		if release {
			<-b.sem
		}
	}()
	agent, err := core.ConnectACPExternal(ctx, config)
	if err != nil {
		return Info{}, err
	}
	cwd, err := externalACPCwd(config)
	if err != nil {
		return Info{}, errors.Join(err, agent.Close(context.WithoutCancel(ctx), ""))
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
		return Info{}, errors.Join(err, agent.Close(context.WithoutCancel(ctx), ""))
	}
	lifetime, stop := context.WithCancel(context.WithoutCancel(ctx))
	entry := &externalTask{ctx: lifetime, cancel: stop,
		info: Info{
			ID: id.New("acp"), Name: request.Name, DisplayName: request.DisplayName, Role: request.Role,
			Status: "running", Location: &Location{Folder: cwd},
		},
		archiveOnFinish: request.script != nil && request.script.once,
		agent:           agent, session: sessionID, run: true, done: make(chan struct{}),
	}
	entry.info.Sources, entry.info.Acceptance = a.Sources, a.Acceptance
	entry.info.priorChecks = priorChecks(b.History)
	initial := newExternalInput(ctx, a.Prompt())
	initial.revision = entry.info.receive()
	entry.trace = newTaskTrace(lifetime, b.Event, entry.info, "/root")
	if entry.trace != nil {
		entry.trace.identity.Path = "/root/" + request.Name
	}
	// Hosts that do not supply a mode keep their original prompt.
	if !plan.HasMode(ctx) {
		entry.mode = prompt.Execute
	}
	b.mu.Lock()
	if b.names[request.Name] != nil {
		b.mu.Unlock()
		stop()
		err := errs.Wrap(errs.CodeConflict, "name is already in use. Use clara__subagent__send or choose another name", errs.ErrConflict)
		return Info{}, errors.Join(err, agent.Close(context.WithoutCancel(ctx), sessionID))
	}
	b.tasks[entry.info.ID] = entry
	b.names[request.Name] = entry
	info := entry.info
	b.mu.Unlock()
	release = false
	go b.execute(entry, initial)
	return info, nil
}

func (b *ACPBackend) listSessions(ctx context.Context, role string, cursor *string) (acpsdk.ListSessionsResponse, error) {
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

func (b *ACPBackend) execute(entry *externalTask, input externalInput) {
	for {
		status, text, err := entry.prompt(input)
		paged, saveErr := core.PageOutput(entry.ctx, text)
		if saveErr != nil {
			status, err = "failed", errors.Join(err, saveErr)
			paged = text
		}
		b.mu.Lock()
		entry.info.paged = paged != text
		entry.info.Status, entry.info.Result, entry.info.Error = status, paged, ""
		entry.mode = ""
		if err != nil {
			entry.info.Error = err.Error()
		}
		if status == "completed" {
			entry.info.consume(input.revision)
			entry.mode = input.mode
		}
		if entry.info.Status == "completed" && len(entry.pending) > 0 && !entry.closed {
			input = entry.pending[0]
			entry.pending = entry.pending[1:]
			entry.info.Status, entry.info.Result, entry.info.paged = "running", "", false
			b.mu.Unlock()
			continue
		}
		entry.info.finishReport(entry.ctx, text)
		entry.info.Archived = entry.archiveOnFinish
		entry.archiveOnFinish = false
		entry.run = false
		entry.pending = nil
		<-b.sem
		close(entry.done)
		b.mu.Unlock()
		return
	}
}

func (b *ACPBackend) Send(ctx context.Context, target, text string, follow bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entry := b.lookup(target)
	if entry == nil {
		return errs.ErrNotFound
	}
	in, _ := ctx.Value(instructionKey{}).(taskInstruction)
	a, err := taskAssignment(ctx, in, text, nil, b.ResolveSource)
	if err != nil {
		return err
	}
	prior := priorChecks(b.History)
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry.closed {
		return errs.Wrap(errs.CodeConflict, "target is closed and cannot receive messages", errs.ErrConflict)
	}
	next := entry.info
	next.Archived = false
	next.priorChecks = prior
	body, err := next.revise(a)
	if err != nil {
		return err
	}
	input := newExternalInput(ctx, body)
	input.revision = next.ReceivedRevision
	if entry.run {
		entry.info = next
		entry.pending = append(entry.pending, input)
		return nil
	}
	if !follow {
		return errs.Wrap(errs.CodeConflict, "the target has finished. Use clara__subagent__send for another turn", errs.ErrConflict)
	}
	select {
	case b.sem <- struct{}{}:
	default:
		return errs.ErrBusy
	}
	entry.run = true
	entry.info = next
	entry.info.Status, entry.info.Result, entry.info.Error, entry.info.paged = "running", "", "", false
	entry.done = make(chan struct{})
	go b.execute(entry, input)
	return nil
}

func (b *ACPBackend) Wait(ctx context.Context, target string, timeout time.Duration) (Info, error) {
	entry := b.lookup(target)
	if entry == nil {
		return Info{}, errors.New("acp: target not found")
	}
	b.mu.Lock()
	done := entry.done
	info := entry.info
	running := entry.run
	b.mu.Unlock()
	if done == nil || !running {
		return info, nil
	}
	if timeout <= 0 {
		timeout = core.ToolLimitsFrom(ctx).TaskWait
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return info, ctx.Err()
	case <-timer.C:
		return info, context.DeadlineExceeded
	case <-done:
		b.mu.Lock()
		defer b.mu.Unlock()
		if entry.done != done || entry.closed {
			return Info{}, errs.ErrConflict
		}
		return entry.info, nil
	}
}

func (b *ACPBackend) Interrupt(ctx context.Context, target string) error {
	return b.stop(ctx, target, false)
}

func (b *ACPBackend) stop(ctx context.Context, target string, archive bool) error {
	entry := b.lookup(target)
	if entry == nil {
		return errors.New("acp: target not found")
	}
	b.mu.Lock()
	if entry.closed {
		b.mu.Unlock()
		return errs.ErrNotFound
	}
	if !entry.run {
		entry.info.Archived = entry.info.Archived || archive
		b.mu.Unlock()
		return nil
	}
	entry.archiveOnFinish = entry.archiveOnFinish || archive
	done := entry.done
	b.mu.Unlock()
	if err := entry.agent.Cancel(ctx, entry.session); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

func (b *ACPBackend) List(context.Context) ([]Info, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Info, 0, len(b.tasks))
	for _, entry := range b.tasks {
		out = append(out, entry.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (b *ACPBackend) CloseTask(ctx context.Context, target string) error {
	entry := b.lookup(target)
	if entry == nil {
		return errors.New("acp: target not found")
	}
	b.mu.Lock()
	if entry.closed {
		b.mu.Unlock()
		return errs.ErrNotFound
	}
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

func (b *ACPBackend) lookup(target string) *externalTask {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry := b.tasks[target]; entry != nil {
		return entry
	}
	return b.names[target]
}

var _ Backend = (*ACPBackend)(nil)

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
