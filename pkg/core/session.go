package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"clara/pkg/model"
	"clara/pkg/util/errs"
	"clara/pkg/util/id"
)

// Session owns a single foreground run over an injected Agent.
type Session struct {
	engine         Agent
	persistTimeout time.Duration
	store          Store
	mu             sync.Mutex
	state          State
	changed        chan struct{}
	sequence       uint64
	eventBytes     int
	active         *Run
	summary        SummaryWorker
	closed         bool
}

func NewSession(ctx context.Context, engine Agent, store Store) (*Session, error) {
	if engine == nil {
		return nil, errs.New(errs.CodeInvalidArgument, "session requires an Agent")
	}
	if store == nil {
		store = NewMemoryStore()
	}
	state := State{ID: id.New("session"), Revision: 1}
	if err := store.Save(ctx, state); err != nil {
		return nil, err
	}
	return &Session{engine: engine, store: store, state: state, changed: make(chan struct{}), persistTimeout: ToolLimitsFrom(ctx).PersistTimeout}, nil
}

func OpenSession(ctx context.Context, engine Agent, store Store, sessionID string) (*Session, error) {
	if engine == nil || store == nil {
		return nil, errs.New(errs.CodeInvalidArgument, "session requires an Agent and store")
	}
	state, err := store.Load(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	s := &Session{engine: engine, store: store, state: state, changed: make(chan struct{}), persistTimeout: ToolLimitsFrom(ctx).PersistTimeout}
	// Assign stable IDs once to pre-versioned queues before allowing a withdrawal.
	upgraded := false
	for i, input := range s.state.Queued {
		if input.ID == "" {
			s.state.QueueVersion++
			input.ID = id.New("input")
			input.Sequence = s.state.QueueVersion
			input.FollowUp = input.Message.Metadata != nil && input.Message.Metadata.Kind == "followup"
			s.state.Queued[i] = input
			upgraded = true
		}
	}
	for _, event := range state.Events {
		s.sequence = event.Sequence
		s.eventBytes += len(event.Data)
	}
	if state.ActiveRun != "" && len(state.Script) == 0 {
		s.resolvePending()
		if err := s.emitLocked("run.cancelled", map[string]string{"reason": "recovered interrupted run"}); err != nil {
			return nil, err
		}
		s.state.ActiveRun = ""
		upgraded = true
	}
	if upgraded {
		if err := s.saveLocked(ctx); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.ID
}

// ContextState returns a copy of the host-owned model-window checkpoint.
func (s *Session) ContextState() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.state.ContextState)
}

func (s *Session) Messages() []model.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.state.Messages)
}

// Run is a cancellable foreground turn.
type Run struct {
	wake    chan struct{}
	ID      string
	cancel  context.CancelFunc
	done    chan struct{}
	step    int
	session *Session
	ctx     context.Context
	capture func(context.Context, model.Message) (json.RawMessage, error)
	sealed  bool
	stopped atomic.Bool
	result  *AgentResult
	err     error
}

func (r *Run) Wait(ctx context.Context) (*AgentResult, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.done:
		return r.result, r.err
	}
}

func (r *Run) Cancel() {
	r.stopped.Store(true)
	r.cancel()
}
func (r *Run) Steer(message model.Message) error    { return r.queue(message, false) }
func (r *Run) FollowUp(message model.Message) error { return r.queue(message, true) }

func (r *Run) sample(message model.Message) (json.RawMessage, error) {
	if r.capture == nil || message.Role != model.MessageRoleUser {
		return nil, nil
	}
	data, err := r.capture(r.ctx, message)
	if err != nil {
		return nil, err
	}
	if data != nil && !json.Valid(data) {
		return nil, errors.New("invalid host input snapshot")
	}
	return slices.Clone(data), nil
}

func (r *Run) queue(message model.Message, follow bool) error {
	if message.Role != model.MessageRoleUser {
		return errs.New(errs.CodeInvalidArgument, "queued input must be a user message")
	}
	if r.ctx.Err() != nil {
		return errs.ErrConflict
	}
	metadata := &model.MessageMetadata{Kind: "steering", TurnID: r.ID}
	if message.Metadata != nil {
		metadata.QuestionID = message.Metadata.QuestionID
		metadata.TaskRevision = message.Metadata.TaskRevision
	}
	if message.Metadata != nil && message.Metadata.PlanMode != nil {
		metadata.PlanMode = new(*message.Metadata.PlanMode)
	}
	if follow {
		metadata.Kind, metadata.TurnID = "followup", ""
	}
	message.Metadata = metadata
	data, err := r.sample(message)
	if err != nil {
		return err
	}
	s := r.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.sealed || s.active != r || r.ctx.Err() != nil {
		return errs.ErrConflict
	}
	previous := s.state
	s.state.QueueVersion++
	input := QueuedInput{ID: id.New("input"), Sequence: s.state.QueueVersion, FollowUp: follow, Message: message, Data: data, PlanMode: metadata.PlanMode}
	s.state.Queued = append(previous.Queued, input)
	persist, cancel := s.persistence(context.WithoutCancel(r.ctx))
	defer cancel()
	if err := s.saveLocked(persist); err != nil {
		s.state = previous
		return err
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *Session) appendInput(input QueuedInput) {
	if input.PlanMode != nil && input.Message.Metadata != nil {
		meta := *input.Message.Metadata
		meta.PlanMode = new(*input.PlanMode)
		input.Message.Metadata = &meta
	}
	if input.Data != nil {
		s.state.Inputs = append(s.state.Inputs, InputSnapshot{At: len(s.state.Messages), Data: input.Data})
	}
	s.state.Messages = append(s.state.Messages, input.Message)
}

// At a tool boundary only steering is eligible. At a final boundary the
// entire remaining queue becomes one new turn in its original order.
func (s *Session) takeInputs(idle bool) []string {
	var kept []QueuedInput
	var ids []string
	var turn string
	for _, input := range s.state.Queued {
		if input.FollowUp && !idle {
			kept = append(kept, input)
			continue
		}
		var meta model.MessageMetadata
		if input.Message.Metadata != nil {
			meta = *input.Message.Metadata
		}
		meta.SubmissionID, meta.SubmissionMode = input.ID, "steer"
		if input.FollowUp {
			meta.SubmissionMode = "followup"
		}
		if idle {
			if turn == "" {
				turn = id.New("turn")
			}
			meta.Kind, meta.TurnID = "followup", turn
		}
		input.Message.Metadata = &meta
		s.appendInput(input)
		ids = append(ids, input.ID)
	}
	if len(ids) > 0 {
		s.state.QueueVersion++
		s.state.Queued = kept
	}
	return ids
}

func (r *Run) drain(items []model.Message, idle bool) ([]model.Message, error) {
	inputs := make([]QueuedInput, len(items))
	for i, message := range items {
		if message.Metadata != nil && message.Metadata.Kind == model.MessageKindInternalTurn {
			inputs[i].Message = message
			continue
		}
		data, err := r.sample(message)
		if err != nil {
			return nil, err
		}
		inputs[i] = QueuedInput{Message: message, Data: data}
	}
	s := r.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.ctx.Err() != nil {
		return nil, r.ctx.Err()
	}
	previous := s.state
	for _, input := range inputs {
		s.appendInput(input)
	}
	ids := s.takeInputs(idle)
	drained := s.state.Messages[len(previous.Messages):]
	if len(drained) == 0 {
		if idle {
			r.sealed = true
		}
		return nil, nil
	}
	persist, cancel := s.persistence(context.WithoutCancel(r.ctx))
	defer cancel()
	var err error
	if len(ids) > 0 {
		err = s.checkpointEventLocked(persist, "input.delivered", ids)
	} else {
		err = s.saveLocked(persist)
	}
	if err != nil {
		s.state = previous
		return nil, err
	}
	return slices.Clone(drained), nil
}

func (s *Session) Active() *Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

func (s *Session) Start(ctx context.Context, call AgentStreamCall) (*Run, error) {
	return s.start(ctx, call, nil)
}

func (s *Session) start(ctx context.Context, call AgentStreamCall, batch *returnedBatch) (*Run, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(call.Messages) == 0 && call.Prompt == "" && len(call.Files) == 0 {
		return nil, errs.New(errs.CodeInvalidArgument, "a new message is required")
	}
	input := slices.Clone(call.Messages)
	hasPrompt := call.Prompt != "" || len(call.Files) > 0
	if hasPrompt {
		input = append(input, model.NewUserMessage(call.Prompt, call.Files...))
		call.Prompt = ""
		call.Files = nil
	}
	for i := len(input) - 1; i >= 0; i-- {
		if input[i].Role == model.MessageRoleUser && input[i].Metadata == nil {
			input[i].Metadata = &model.MessageMetadata{Kind: "user", TurnID: id.New("turn")}
			break
		}
	}
	run := &Run{wake: make(chan struct{}, 1), ID: id.New("run"), done: make(chan struct{}), session: s, ctx: ctx, capture: call.CaptureInput}
	// An explicit prompt follows supplied history (including a task history fork).
	// Otherwise the trailing user messages are a single submitted batch.
	at := len(input)
	if hasPrompt {
		at--
	} else {
		for at > 0 && input[at-1].Role == model.MessageRoleUser {
			at--
		}
	}
	var data json.RawMessage
	if at < len(input) {
		var err error
		data, err = run.sample(input[at])
		if err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errs.ErrConflict
	}
	if s.active != nil {
		return nil, errs.ErrBusy
	}
	previous := s.state
	if batch != nil {
		if batch.version != s.state.QueueVersion {
			return nil, errs.ErrConflict
		}
		s.state.Returned = slices.DeleteFunc(slices.Clone(s.state.Returned), func(input QueuedInput) bool { return batch.id == "" || batch.id == input.ID })
		s.state.QueueVersion++
	}
	s.takeInputs(true)
	call.Messages = append(slices.Clone(s.state.Messages), input...)
	if data != nil {
		s.state.Inputs = append(s.state.Inputs, InputSnapshot{At: len(s.state.Messages) + at, Data: data})
	}
	s.state.Messages = slices.Clone(call.Messages)
	runCtx, cancel := context.WithCancel(ctx)
	run.cancel, run.ctx = cancel, runCtx
	s.state.ActiveRun = run.ID
	if err := s.checkpointEventLocked(ctx, "run.started", s.state.Messages[len(previous.Messages):]); err != nil {
		cancel()
		s.state = previous
		return nil, err
	}
	s.active = run
	go s.execute(runCtx, run, call)
	return run, nil
}

// ResumeScript reattaches the unresolved script to its original foreground turn.
func (s *Session) ResumeScript(ctx context.Context, call AgentStreamCall) (*Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil || s.closed {
		return nil, errs.ErrBusy
	}
	if s.state.ActiveRun == "" || len(s.state.Script) == 0 {
		return nil, nil
	}
	// Keep paired results from the rest of the interrupted tool round.
	s.state.Pending = slices.DeleteFunc(s.state.Pending, func(p Pending) bool { return p.Call.ToolName == "codemode" && p.Result == nil })
	for i := range s.state.Staged {
		s.state.Staged[i].Content = slices.DeleteFunc(slices.Clone(s.state.Staged[i].Content), func(p model.MessagePart) bool {
			c, ok := model.AsMessagePart[model.ToolCallPart](p)
			return ok && c.ToolName == "codemode" && !slices.ContainsFunc(s.state.Pending, func(v Pending) bool { return v.Call.ToolCallID == c.ToolCallID })
		})
	}
	s.state.Staged = slices.DeleteFunc(s.state.Staged, func(m Message) bool { return len(m.Content) == 0 })
	s.resolvePending()
	call.Messages = slices.Clone(s.state.Messages)
	runCtx, cancel := context.WithCancel(ctx)
	run := &Run{wake: make(chan struct{}, 1), ID: s.state.ActiveRun, done: make(chan struct{}), session: s, ctx: runCtx, capture: call.CaptureInput, cancel: cancel}
	s.active = run
	go s.execute(runCtx, run, call)
	return run, nil
}

func (s *Session) execute(ctx context.Context, run *Run, call AgentStreamCall) {
	mode := &CodeMode{}
	if supplied := call.CodeMode; supplied != nil {
		mode.Subagents, mode.FinalTool, mode.Recover = supplied.Subagents, supplied.FinalTool, supplied.Recover
	}
	s.mu.Lock()
	mode.Pending = s.state.Script
	s.mu.Unlock()
	mode.Save = func(ctx context.Context, raw json.RawMessage) error {
		return s.commit(ctx, func() { s.state.Script = raw })
	}
	call.CodeMode = mode
	defer run.cancel()
	prepare, onContext := call.PrepareStep, call.OnContextState
	if engine, ok := s.engine.(*agent); ok && prepare == nil {
		prepare = engine.settings.prepareStep
	}
	var replacementContext json.RawMessage
	if prepare != nil {
		var pending int
		call.PrepareStep = func(ctx context.Context, step PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
			s.mu.Lock()
			step.session = s
			step.ContextState, step.Inputs = s.promptStateLocked()
			s.mu.Unlock()
			if !step.RecoverContext {
				pending = 0
				if len(step.Inputs) != 0 {
					pending = len(step.Messages) - step.Inputs[0].At
				}
			}
			step.PendingInputs = pending
			next, result, err := prepare(ctx, step)
			replacementContext = nil
			if err == nil && result.History != nil {
				replacementContext = slices.Clone(result.ContextState)
			}
			return next, result, err
		}
	}
	call.OnContextState = func(state json.RawMessage) error {
		if err := s.checkpointPrompt(ctx, nil, state); err != nil {
			return err
		}
		if onContext != nil {
			return onContext(s.ContextState())
		}
		return nil
	}
	hostCall, hostResult, hostStep := call.OnToolCall, call.OnToolResult, call.OnStepFinish
	hostModel, hostHistory := call.OnModelMessages, call.OnHistory
	if reset := call.OnStreamReset; reset != nil {
		call.OnStreamReset = func() error {
			if err := reset(); err != nil {
				return err
			}
			// Save the reset before replacement deltas can evict it from the replay queue.
			s.mu.Lock()
			defer s.mu.Unlock()
			persist, cancel := s.persistence(ctx)
			defer cancel()
			return s.checkpointEventLocked(persist, "model.stream_reset", nil)
		}
	}
	hostStepStart := call.OnStepStart
	call.OnStepStart = func(step int) error {
		s.mu.Lock()
		run.step = step
		s.mu.Unlock()
		if hostStepStart != nil {
			return hostStepStart(step)
		}
		return nil
	}
	if review := call.BeforeFinish; review != nil {
		pending := func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, in := range s.state.Queued {
				if in.Message.Metadata != nil && in.Message.Metadata.Kind == "steering" {
					return true
				}
			}
			return false
		}
		call.BeforeFinish = func(ctx context.Context, history []Message, candidate string) (FinishDecision, error) {
			recheck := FinishDecision{Feedback: "New instructions arrived. Reconcile them before finishing."}
			if pending() {
				return recheck, nil
			}
			result, err := review(ctx, history, candidate)
			if pending() {
				return recheck, nil
			}
			return result, err
		}
	}
	hostSteer, hostFollow := call.Steer, call.FollowUp
	var queueErr error
	drain := func(idle bool) []model.Message {
		var items []model.Message
		if hostSteer != nil {
			items = hostSteer()
		}
		if idle && hostFollow != nil {
			items = append(items, hostFollow()...)
		}
		if queueErr != nil {
			return nil
		}
		items, queueErr = run.drain(items, idle)
		if queueErr != nil {
			run.cancel()
			return nil
		}
		return items
	}
	call.Steer = func() []model.Message {
		if call.RestUntil != nil {
			if delay := time.Until(call.RestUntil()); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
				case <-timer.C:
				case <-run.wake:
				}
				timer.Stop()
			}
			select {
			case <-run.wake:
			default:
			}
		}
		return drain(false)
	}
	call.FollowUp = func() []model.Message { return drain(true) }
	call.followUpDrainsSteering = true
	hostChunk, hostDelivery := call.OnChunk, call.deliveredChunk
	call.chunkDelivery = func(part model.StreamPart) chunkDelivery {
		delivery := hostDelivery(part)
		if sessionDelta(part) {
			return max(delivery, chunkPublished)
		}
		return delivery
	}
	call.OnChunk = func(part model.StreamPart) error {
		if sessionDelta(part) {
			if err := s.Emit(ctx, string(part.Type), part); err != nil {
				return err
			}
		}
		if hostChunk != nil {
			return hostChunk(part)
		}
		return nil
	}
	call.OnHistory = func(history []model.Message) error {
		if err := s.checkpointPrompt(ctx, history, replacementContext); err != nil {
			return err
		}
		replacementContext = nil
		if hostHistory != nil {
			return hostHistory(history)
		}
		return nil
	}
	call.OnModelMessages = func(messages []model.Message) error {
		if err := s.commit(ctx, func() {
			s.state.Staged = slices.Clone(messages)
			for _, msg := range messages {
				for _, part := range msg.Content {
					if item, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !item.ProviderExecuted {
						s.state.Pending = append(s.state.Pending, Pending{Call: item})
					}
				}
			}
		}); err != nil {
			return err
		}
		if hostModel != nil {
			return hostModel(messages)
		}
		return nil
	}
	call.OnToolCall = func(item model.ToolCallContent) error {
		if err := s.Emit(ctx, "tool.call", item); err != nil {
			return err
		}
		if hostCall != nil {
			return hostCall(item)
		}
		return nil
	}
	call.OnToolResult = func(item model.ToolResultContent) error {
		if err := s.commit(ctx, func() {
			for i, pending := range s.state.Pending {
				if pending.Call.ToolCallID == item.ToolCallID {
					if item.ToolName == "codemode" {
						s.state.Script = nil
					}
					s.state.Pending[i].Result = &model.ToolResultPart{ToolCallID: item.ToolCallID, Output: item.Result, ClientMetadata: item.ClientMetadata}
					break
				}
			}
		}); err != nil {
			return err
		}
		if err := s.Emit(ctx, "tool.result", item); err != nil {
			return err
		}
		if hostResult != nil {
			return hostResult(item)
		}
		return nil
	}
	call.OnStepFinish = func(step StepResult) error {
		var eventErr error
		if err := s.commit(ctx, func() {
			s.state.Messages = append(s.state.Messages, step.Messages...)
			s.state.Pending = nil
			s.state.Staged = nil
			eventErr = s.emitLocked("step.completed", step.Response)
		}); err != nil {
			return err
		}
		if eventErr != nil {
			return eventErr
		}
		if hostStep != nil {
			return hostStep(step)
		}
		return nil
	}
	result, err := s.engine.Stream(ctx, call)
	err = errors.Join(err, queueErr, result.CompletionError())
	s.mu.Lock()
	defer s.mu.Unlock()
	run.sealed = true
	s.state.Script = nil
	s.resolvePending()
	if run.stopped.Load() && len(s.state.Queued) > 0 {
		s.state.Returned = append(s.state.Returned, s.state.Queued...)
		s.state.Queued = nil
		s.state.QueueVersion++
	}
	kind, detail := "run.completed", ""
	if err != nil {
		kind, detail = "run.failed", err.Error()
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			kind = "run.cancelled"
		}
	}
	err = errors.Join(err, s.emitLocked(kind, map[string]string{"error": detail}))
	s.state.ActiveRun = ""
	persist, stop := s.persistence(context.WithoutCancel(ctx))
	defer stop()
	if saveErr := s.saveLocked(persist); saveErr != nil {
		err = errors.Join(err, saveErr)
		if events := s.state.Events; len(events) > 0 {
			terminal := &events[len(events)-1]
			body, _ := json.Marshal(map[string]string{"error": err.Error()})
			s.eventBytes += len(body) - len(terminal.Data)
			terminal.Kind, terminal.Data = "run.failed", body
		}
	}
	run.result, run.err = result, err
	s.active = nil
	close(run.done)
}

func (s *Session) resolvePending() {
	staged := len(s.state.Staged) > 0
	s.state.Messages = append(s.state.Messages, s.state.Staged...)
	s.state.Staged = nil
	if len(s.state.Pending) == 0 {
		return
	}
	assistant, results := model.Message{Role: model.MessageRoleAssistant}, model.Message{Role: model.MessageRoleTool}
	for _, pending := range s.state.Pending {
		assistant.Content = append(assistant.Content, pending.Call)
		part := pending.Result
		if part == nil {
			part = &model.ToolResultPart{ToolCallID: pending.Call.ToolCallID, Output: model.ToolResultOutputContentError{Error: errors.New("interrupted before a result was recorded. Check the workspace before retrying")}}
		}
		results.Content = append(results.Content, *part)
	}
	if !staged {
		s.state.Messages = append(s.state.Messages, assistant)
	}
	s.state.Messages = append(s.state.Messages, results)
	s.state.Pending = nil
}

func sessionDelta(part model.StreamPart) bool {
	return part.Type == model.StreamPartTypeTextDelta || part.Type == model.StreamPartTypeReasoningDelta || part.Type == model.StreamPartTypeToolInputDelta
}

func (s *Session) checkpointEventLocked(ctx context.Context, kind string, payload any) error {
	events, sequence, eventBytes := s.state.Events, s.sequence, s.eventBytes
	s.state.Events = slices.Clone(events)
	err := s.emitLocked(kind, payload)
	if err == nil {
		err = s.saveLocked(ctx)
	}
	if err != nil {
		s.state.Events, s.sequence, s.eventBytes = events, sequence, eventBytes
	}
	return err
}

// RewriteHistory applies an idle history edit and invalidates the prompt window.
func (s *Session) RewriteHistory(ctx context.Context, rewrite func([]model.Message) ([]model.Message, error)) error {
	return s.RewritePrompt(ctx, func(messages []model.Message, _ json.RawMessage, _ []InputSnapshot) ([]model.Message, json.RawMessage, error) {
		history, err := rewrite(messages)
		return history, nil, err
	})
}

// RewritePrompt atomically replaces idle history and its anchored host state.
func (s *Session) RewritePrompt(ctx context.Context, rewrite func([]model.Message, json.RawMessage, []InputSnapshot) ([]model.Message, json.RawMessage, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errs.ErrConflict
	}
	if s.active != nil {
		return errs.ErrBusy
	}
	history, window, err := rewrite(s.promptSnapshotLocked())
	if err != nil {
		return err
	}
	if err := s.checkpointPromptLocked(ctx, history, window); err != nil {
		return err
	}
	s.cancelSummaryLocked()
	return nil
}

// PromptSnapshot returns the transcript and its prompt window at the same revision.
func (s *Session) PromptSnapshot() ([]model.Message, json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.state.Messages), slices.Clone(s.state.ContextState)
}

// PromptSnapshotWithInputs also includes accepted input snapshots awaiting preparation.
func (s *Session) PromptSnapshotWithInputs() ([]model.Message, json.RawMessage, []InputSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.promptSnapshotLocked()
}

func (s *Session) promptSnapshotLocked() ([]model.Message, json.RawMessage, []InputSnapshot) {
	window, inputs := s.promptStateLocked()
	return slices.Clone(s.state.Messages), window, inputs
}

func (s *Session) promptStateLocked() (json.RawMessage, []InputSnapshot) {
	inputs := slices.Clone(s.state.Inputs)
	for i := range inputs {
		inputs[i].Data = slices.Clone(inputs[i].Data)
	}
	return slices.Clone(s.state.ContextState), inputs
}

// checkpointPrompt installs a replacement and its window in a single store revision.
func (s *Session) checkpointPrompt(ctx context.Context, history []model.Message, window json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.summary != nil && len(window) != 0 {
		window = s.summary.FillReady(window)
	}
	return s.checkpointPromptLocked(ctx, history, window)
}

func (s *Session) checkpointPromptLocked(ctx context.Context, history []model.Message, window json.RawMessage) error {
	if history == nil && len(s.state.Inputs) == 0 && bytes.Equal(window, s.state.ContextState) {
		return nil
	}
	previous := s.state
	if history != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.state.Messages = slices.Clone(history)
	}
	s.state.ContextState = slices.Clone(window)
	s.state.Inputs = nil
	persist, cancel := s.persistence(context.WithoutCancel(ctx))
	defer cancel()
	if err := s.saveLocked(persist); err != nil {
		s.state = previous
		return err
	}
	return nil
}

func (s *Session) commit(ctx context.Context, update func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	update()
	persist, cancel := s.persistence(context.WithoutCancel(ctx))
	defer cancel()
	return s.saveLocked(persist)
}

func (s *Session) persistence(ctx context.Context) (context.Context, context.CancelFunc) {
	limits, _ := ctx.Value(toolLimitsKey{}).(ToolLimits)
	if limits.PersistTimeout <= 0 {
		limits.PersistTimeout = cmp.Or(s.persistTimeout, DefaultPersistTimeout)
		ctx = WithToolLimits(ctx, limits)
	}
	return context.WithTimeout(ctx, limits.PersistTimeout)
}

func (s *Session) saveLocked(ctx context.Context) error {
	state := s.state
	state.ContextState = slices.Clone(s.state.ContextState)
	state.Revision++
	if err := s.store.Save(ctx, state); err != nil {
		return err
	}
	s.state.Revision = state.Revision
	return nil
}

func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	run := s.active
	if !s.closed {
		if s.summary != nil && run == nil {
			// A completed worker can be waiting for this lock. If the store
			// already moved on, the next open will validate the saved marker.
			_ = s.saveSummaryLocked(ctx, s.summary.FillReady(s.state.ContextState))
		}
		s.closed = true
		s.cancelSummaryLocked()
		close(s.changed)
		s.changed = make(chan struct{})
	}
	s.mu.Unlock()
	if run == nil {
		return nil
	}
	run.cancel()
	_, err := run.Wait(ctx)
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	return err
}
