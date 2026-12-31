package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	ent "clara/ent/cloud"
	contexttools "clara/internal/selected/agent/agent/context"
	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud/inspection"
	"clara/internal/selected/agent/cloud/recovery"
	"clara/internal/selected/agent/cloud/toolset"
	"clara/internal/selected/channels/agent"
	msgcontract "clara/internal/selected/channels/agent/contract"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/compaction"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/redaction"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	accounting "clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/plan"
	questiontool "clara/pkg/tool/question"
	"clara/pkg/tool/subagent"
	"clara/pkg/tool/terminal"
)

func (s *Service) Stream(ctx context.Context, j turnstate.Job, state *checkpoint.State, language model.LanguageModel) error {
	return s.streamConversation(ctx, j, state, language, roles.CodingRole)
}

func (s *Service) streamConversation(ctx context.Context, j turnstate.Job, state *checkpoint.State, language model.LanguageModel, role roles.Role) error {
	tools, cwd, err := s.Tools.PrepareTools(ctx, &j, state)
	if err != nil {
		return err
	}
	return s.StreamModel(ctx, j, state, language, tools, cwd, role)
}

func (s *Service) StreamModel(ctx context.Context, j turnstate.Job, state *checkpoint.State, language model.LanguageModel, tools []tool.Tool, cwd func() string, role roles.Role) error {
	defer j.MCP.Close()
	ctx, desktops := device.MonitorDesktops(ctx, state.DevicePin)
	if j.Tick != nil {
		// Heartbeats enter StreamModel directly, outside Execute.
		var releaseActivity func()
		ctx, releaseActivity = s.Devices.TrackActivity(ctx, j.Account, j.Conversation, j.Turn)
		defer releaseActivity()
		desktops.OnMutation = s.TickDesktopMarker(j)
	}
	limits := s.Settings.Limits()
	ctx = core.WithToolLimits(ctx, core.ToolLimits{
		Timeout: limits.ToolTimeout, PersistTimeout: limits.PersistTimeout, Parallel: limits.ParallelTools,
		OutputBytes: limits.OutputBytes,
		Store:       inspection.Outputs{DB: s.DB, Conversation: j.Conversation},
	})
	ctx = plan.WithMode(ctx, j.InPlanMode())
	details := role == roles.CodingRole
	imageViews := viewtools.New(s.Workspace.RunWorkspaceFiles(j, cwd), s.ImageReferenceSecrets, j.Conversation, "", imagelimits.ForModel(language))
	tools = imageViews.AppendTool(tools)
	terminals, terminalErr := s.Terminals.ForConversation(ctx, j, cwd)
	if terminalErr != nil {
		return terminalErr
	}
	tools = append(tools, terminals.Tools()...)
	if j.Background == nil {
		j.Background = &prompt.BackgroundSummary{}
		defer j.Background.Close()
	}
	var stepUsage model.Usage
	var currentPrompt prompting.Request
	var nextWindow json.RawMessage
	var childMemory atomic.Pointer[checkpoint.MemoryChange]
	var automaticOperation string
	var startCompaction func(context.Context) error
	editor := &contexttools.Editor{
		Persist: func(rewrite *checkpoint.Rewrite) error {
			next := *state
			next.Rewrite = rewrite
			if err := s.Checkpoint.Save(ctx, j, &next); err != nil {
				return err
			}
			*state = next
			return nil
		},
		Compress: func(ctx context.Context, rewrite *checkpoint.Rewrite, history []model.Message) ([]model.Message, error) {
			window, _ := prompt.LoadWindow(state.PromptWindow)
			p := currentPrompt
			p.Rewrite = rewrite
			p.CompactionRetry = func(ctx context.Context, attempt int, cause *core.ProviderError, delay time.Duration) {
				s.Retry.EmitCompactionRetry(ctx, j.Conversation, rewrite.Operation, attempt, cause, delay)
			}
			result, err := p.Prepare(ctx, language, history, window, true)
			return result.History, err
		},
	}
	if j.Tick == nil {
		startCompaction = func(ctx context.Context) error {
			if automaticOperation != "" {
				return nil
			}
			var err error
			automaticOperation, err = s.Context.StartRunOperation(ctx, j, "compress")
			return err
		}
		editor.Start = func(ctx context.Context, action string) (string, error) {
			return s.Context.StartRunOperation(ctx, j, action)
		}
		editor.Fail = func(operation string) error {
			return s.DB.Write(ctx, func(tx *ent.Tx) error {
				return compaction.FinishContextOperation(ctx, s.DB, tx, j.Conversation, operation, "failed")
			})
		}
	}
	if state.Rewrite != nil {
		editor.Replacement = state.Rewrite.History
		editor.Prefix = state.Rewrite.Prefix
	}
	var steeringErr error
	drain := func() []model.Message {
		if steeringErr != nil || state.Complete || j.Tick != nil {
			return nil
		}
		var input []model.Message
		stepJob := j
		stepJob.Cwd = cwd()
		input, steeringErr = s.Receive(ctx, stepJob, state)
		return input
	}
	effort := core.RuntimeEffort(language, j.RuntimeMode, j.Effort)
	var tasks *subagent.Scope
	{
		names := make([]string, 0, len(tools))
		for _, item := range tools {
			names = append(names, item.Info().Name)
		}
		// The child model determines which visual tools are available.
		if !imageViews.Limits.Supported {
			names = append(names, redaction.ImageViewToolName)
		}

		for _, t := range subagent.Tools(nil, false) {
			names = append(names, t.Info().Name)
		}
		defaultRole := roles.GeneralRole
		if j.Kind != "ordinary" {
			defaultRole = roles.ResearcherRole
		}
		makeChild := s.Subagents.Factory(j, language, cwd, terminals, imageViews, &childMemory)
		manager := subagent.NewManager(makeChild, limits.TaskConcurrency, 1)
		tasks = manager.Scope(ctx, j.Turn, subagent.ScopeOptions{DefaultRole: string(defaultRole), AllowedTools: names, ResolveSource: chats.ConversationSource(s.DB.Client, j.Conversation), History: func() []model.Message {
			return slices.Clone(redaction.RedactImageCalls(state.History))
		},
			OnJoin: func(active bool) {
				kind := "task.wait"
				if !active {
					kind = "task.wait_end"
				}
				_ = s.Events.EmitRunning(ctx, j, kind, "")
			},
			Event: func(ctx context.Context, e subagent.Event) error {
				if !details && e.ScriptID == "" {
					return nil
				}
				return s.Events.EmitRunning(ctx, j, "team", host.PromptJSON(e))
			},
			Usage: func(ctx context.Context, usage model.Usage) error {
				return s.DB.Write(ctx, func(tx *ent.Tx) error {
					if _, err := s.DB.LockAccount(ctx, tx, j.Account); err != nil {
						return err
					}
					return accounting.RecordUsage(ctx, tx, j.Account, usage)
				})
			},
			Publish: func(ctx context.Context, info subagent.Info) error {
				if info.Status == "completed" || info.Status == "failed" || info.Status == "cancelled" {
					s.Retry.EmitModelRetry(ctx, j, retry.ModelRetryStatus{Scope: "task", ScopeID: info.Name})
				}
				return s.Events.EmitRunning(ctx, j, "task", info.Name+" · "+info.Status)
			}})
		defer func() {
			wait := ctx
			if j.ResearchCleanup == nil {
				wait = context.WithoutCancel(ctx)
			}
			cleanup, cancel := context.WithTimeout(wait, limits.PersistTimeout)
			defer cancel()
			if j.ResearchCleanup == nil {
				_ = tasks.Close(cleanup)
				return
			}
			closeTaskScope := func(cleanup context.Context) (tool.Result, error) {
				return tool.Result{}, tasks.Close(cleanup)
			}
			_, _ = j.ResearchCleanup.Run(cleanup, closeTaskScope)
		}()
	}
	tools = toolset.AppendRun(j, tools, language, editor, tasks)
	runtime := s.Runtime.TurnRuntime(ctx, j, state, tasks)
	if j.RuntimeMode == core.Persistent && !runtime.Planning {
		tools = append(tools, runtime.Sleep())
	}
	var options model.ProviderOptions
	if effort != "" {
		options.ReasoningEffort = new(model.ReasoningEffort(effort))
	}
	var toolCalls sync.Map
	sequenceFor := func(id string) int64 {
		value, _ := toolCalls.Load(id)
		sequence, _ := value.(int64)
		return sequence
	}
	progressSaved := false
	var reasoning *relay.ReasoningCapture
	var stepNumber int
	var stepStarted time.Time
	var stepReplyInput *ent.Message
	var stepHasSkipReply, stepHasMessageSend bool
	var lastLocalToolCall string
	stopPreview := func() {}
	defer func() { stopPreview() }()
	attempt := 0
	providerToolIDs := make(map[string]struct{})
	var recoveryAlreadyBlocked bool
	startAttempt := func(attemptCtx context.Context) (context.Context, error) {
		stopPreview()
		reasoning = nil
		if err := s.checkTickForeground(attemptCtx, j); err != nil {
			return attemptCtx, err
		}
		if err := s.Retry.StartAttempt(attemptCtx, j); err != nil {
			return attemptCtx, err
		}
		if details && !state.PrivateImage {
			attemptCtx, reasoning = relay.CaptureReasoning(attemptCtx)
			stopPreview = s.watchReasoningPreview(attemptCtx, j, reasoning)
		}
		return attemptCtx, nil
	}
	engine := core.NewAgent(retry.Model{LanguageModel: language, Start: startAttempt}, core.WithTools(tools...))
	call := core.AgentStreamCall{
		CodeMode: &core.CodeMode{Subagents: tasks, Recover: s.Tools.RecoverScriptTool(j), Pending: state.Script, Save: func(_ context.Context, raw json.RawMessage) error {
			state.Script = raw
			return s.Checkpoint.Save(ctx, j, state)
		}},
		ProviderOptions: options,
		Messages:        state.History,
		Steer:           drain,
		MaxRetries:      new(retry.Limit),
		// Each request opens a new timeline with its own reasoning capture.
		OnStreamReset: func() error { return nil },
		OnRetry: func(err *core.ProviderError, delay time.Duration) {
			attempt++
			s.Retry.EmitModelRetry(ctx, j, retry.RetryStatus(attempt, delay, err))
		},
		OnModelError: func(err error, replayable bool) {
			var persistence *host.CheckpointError
			state.ModelReplayable = new(replayable && !errors.As(err, &persistence))
		},
		OnStepStart: func(step int) error {
			attempt = 0
			clear(providerToolIDs)
			recoveryAlreadyBlocked = state.RecoveryBlocked
			state.ModelReplayable = new(false)
			stepNumber, stepStarted = step, time.Now()
			s.Log.DebugContext(ctx, "agent model step started", "step", step)
			return nil
		},
		PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			if steeringErr != nil {
				return ctx, core.PrepareStepResult{}, steeringErr
			}
			if imageViews.Limits.Supported {
				ctx = relay.WithPrivateResponseTool(ctx, redaction.ImageViewToolName)
			}
			if j.Kind == "clara" {
				if err := host.RequirePersonalAgent(ctx, s.DB.Client, j.Account); err != nil {
					state.ModelReplayable = new(true)
					return ctx, core.PrepareStepResult{}, err
				}
			}
			access, err := s.References.ActiveKnowledgeAccess(ctx, j)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			state.PrivateImage = state.PrivateImage || j.PrivateFilesUsed(imageViews.PrivateUsed.Load())
			if state.PrivateImage {
				ctx = relay.WithoutRequestBodyLogging(ctx)
			}
			history := redaction.RedactImageCalls(step.Messages)
			window, _ := prompt.LoadWindow(state.PromptWindow)
			remapped := false
			if rewrite := state.Rewrite; rewrite != nil && len(rewrite.Anchors) == rewrite.Prefix+1 && window.Matches(history) {
				window, err = window.Remap(rewrite.History, rewrite.Anchors)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				remapped = true
			}
			history, rewritten := editor.Prepare(history)
			if role == roles.ResidentRole && j.Tick == nil {
				stepReplyInput, err = s.Messages.LatestReplyInput(ctx, j)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				accepted, err := s.Messages.ReplyAccepted(ctx, j, state, stepReplyInput)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				if state.ReplyAcceptedFor == nil {
					acceptedFor := int64(0)
					if accepted && stepReplyInput != nil {
						acceptedFor = stepReplyInput.ID
					}
					state.ReplyAcceptedFor = &acceptedFor
				}
			}
			frozen := window.Snapshot
			if n := len(state.PendingContext); n > 0 {
				frozen = state.PendingContext[n-1].Fragments
			}
			p, err := s.Prompting.Prompt(ctx, j, role, cwd(), tools, tasks, frozen)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			if err := s.Prompting.AppendKnowledgePrompt(ctx, j, &p, access); err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			p.Fragments = runtime.PrepareStep(p.Fragments, history, window.Snapshot, step.RecoverContext)
			p.PrivateImage = state.PrivateImage
			p.Inputs = slices.Clone(state.PendingContext)
			for i := range p.Inputs {
				p.Inputs[i].At = max(0, p.Inputs[i].At-len(step.Messages)+len(history))
			}
			if j.ImportantMemoryAllowed() {
				prior := prompting.MemoryFromWindow(window)
				p.Memory = prompting.TranslateMemoryChanges(state.PendingMemory, len(step.Messages)-len(history))
				memory := prior
				if len(p.Memory) > 0 {
					memory = p.Memory[len(p.Memory)-1]
				}
				if rewritten && !remapped && prior.Digest != "" && (len(p.Memory) == 0 || p.Memory[0].At > 0) {
					p.Memory = append([]checkpoint.MemoryChange{prior}, p.Memory...)
				}
				if memory.Digest == "" {
					childMemory.Store(nil)
				} else {
					memory.At = 0
					childMemory.Store(&memory)
				}
			}
			p.Background = j.Background
			currentPrompt = p
			// Tools run after the assembled window is saved. Their context rewrites
			// must use the saved anchors rather than replaying pending changes.
			currentPrompt.Memory, currentPrompt.Inputs = nil, nil
			p.PendingInputs = state.PendingInputs
			p.StartCompaction = startCompaction
			p.CompactionRetry = func(ctx context.Context, attempt int, cause *core.ProviderError, delay time.Duration) {
				s.Retry.EmitCompactionRetry(ctx, j.Conversation, automaticOperation, attempt, cause, delay)
			}
			if rewritten && !remapped {
				// Checkpoints created before anchor maps retain the latest memory above.
				window = prompt.Window{}
			}
			p.ProjectMedia = func(messages []model.Message) ([]model.Message, error) {
				messages, viewed := imageViews.Project(ctx, p, step.StepNumber, messages)
				state.PrivateImage = state.PrivateImage || j.PrivateFilesUsed(imageViews.PrivateUsed.Load())
				final, hasImages, err := s.Images.AttachInputImages(ctx, j, imageViews.Limits, p, messages, viewed)
				if viewed != nil || hasImages {
					ctx = relay.WithoutRequestBodyLogging(ctx)
				}
				return final, err
			}
			result, err := p.Prepare(ctx, language, history, window, step.RecoverContext)
			if err != nil {
				state.ModelReplayable = new(relay.DiagnoseFailure(err).Code != "")
				return ctx, core.PrepareStepResult{}, err
			}
			if result.History == nil && rewritten {
				result.History = history
			}
			if result.History != nil {
				editor.Observe(result.History)
			}
			nextWindow = result.ContextState
			ctx = device.WithToolWorkspace(ctx, cwd())
			return agentfs.WithTimezone(relay.WithModelCall(ctx), p.Timezone), result, nil
		},
		OnHistory: func(history []model.Message) error {
			var toolOperation string
			if state.Rewrite != nil {
				toolOperation = state.Rewrite.Operation
			}
			next := *state
			next.Rewrite, next.History, next.PromptWindow = nil, history, nextWindow
			next.PendingMemory, next.PendingContext = nil, nil
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				if err := checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, &next); err != nil {
					return err
				}
				for _, operation := range []string{toolOperation, automaticOperation} {
					if operation != "" {
						if err := compaction.FinishContextOperation(ctx, s.DB, tx, j.Conversation, operation, "completed"); err != nil {
							return err
						}
					}
				}
				return nil
			}); err != nil {
				return err
			}
			*state = next
			automaticOperation = ""
			return nil
		},
		OnContextState: func(window json.RawMessage) error {
			if bytes.Equal(state.PromptWindow, window) && len(state.PendingMemory) == 0 && len(state.PendingContext) == 0 {
				return nil
			}
			next := *state
			next.PromptWindow, next.PendingMemory, next.PendingContext = window, nil, nil
			if err := s.Checkpoint.Save(ctx, j, &next); err != nil {
				return err
			}
			*state = next
			return nil
		},
		OnChunk: func(part model.StreamPart) error {
			if j.Tick != nil {
				if _, ok := recovery.ProviderToolPart(part); ok {
					j.Tick.EffectStarted = true
				}
			}
			if j.Kind == "ordinary" {
				if id, ok := recovery.ProviderToolPart(part); ok {
					providerToolIDs[id] = struct{}{}
					if !state.RecoveryBlocked {
						if err := s.Recovery.RecordProviderToolBoundary(ctx, j, state); err != nil {
							return err
						}
					}
				}
			}
			if part.Type == model.StreamPartTypeFinish {
				stepUsage = part.Usage
				state.StagedFinal = part.FinishReason == model.FinishReasonStop
			}
			if details && part.Type == model.StreamPartTypeTextDelta && part.Delta != "" {
				return s.Events.EmitRunning(ctx, j, "text.delta", part.Delta)
			}
			return nil
		},
		OnModelMessages: func(messages []model.Message) error {
			messages = checkpoint.PairedProviderTools(messages)
			firstToolBoundary := false
			if j.Kind == "ordinary" && chats.ToolExchange(messages) {
				firstToolBoundary = state.ToolBoundary == nil || !*state.ToolBoundary
				state.ToolBoundary = new(true)
				if !recoveryAlreadyBlocked && len(providerToolIDs) > 0 && recovery.ProviderToolsSaved(messages, providerToolIDs) {
					state.RecoveryBlocked = false
				}
			}
			state.PendingInputs = 0
			state.StagedReplyInputID = 0
			if stepReplyInput != nil {
				state.StagedReplyInputID = stepReplyInput.ID
			}
			stepHasSkipReply, stepHasMessageSend, lastLocalToolCall = false, false, ""
			readTools := make(map[string]bool)
			for _, item := range currentPrompt.Tools {
				info := item.Info()
				if info.Effect == tool.EffectRead {
					readTools[info.Name] = true
				}
			}
			state.ReadCalls = make(map[string]bool)
			for _, message := range messages {
				for _, part := range message.Content {
					call, ok := model.AsMessagePart[model.ToolCallPart](part)
					if !ok || call.ProviderExecuted {
						continue
					}
					delivery := messaging.DeliveryName(call)
					stepHasSkipReply = stepHasSkipReply || delivery == msgcontract.SkipReplyToolName
					stepHasMessageSend = stepHasMessageSend || delivery == "clara__message__send"
					lastLocalToolCall = call.ToolCallID
					if readTools[call.ToolName] {
						state.ReadCalls[call.ToolCallID] = true
					}
				}
			}
			if state.PrivateImage {
				messages = redaction.RedactImageReasoning(messages, 0)
			}
			state.Staged, state.Results, state.Effects = messages, make(map[string]model.Message), make(map[string]bool)
			toolCalls.Clear()
			var progress string
			if details {
				stopPreview()
				if !state.StagedFinal {
					progress = activity.ToolProgress(messages)
				}
			}
			progressSaved = progress != ""
			if j.Tick != nil && lastLocalToolCall != "" {
				if err := s.checkTickTools(ctx, j, stepUsage, true); err != nil {
					return err
				}
			}
			return s.DB.Write(ctx, func(tx *ent.Tx) error {
				if err := checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, state); err != nil {
					return err
				}
				if firstToolBoundary {
					if err := runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, checkpoint.ToolBoundaryEvent, ""); err != nil {
						return err
					}
				}
				if err := accounting.RecordContextUsage(ctx, tx, j, stepUsage); err != nil {
					return err
				}
				if !details {
					return nil
				}
				if reasoning != nil && !state.PrivateImage {
					if err := s.SaveReasoningText(ctx, tx, j, reasoning.Text()); err != nil {
						return err
					}
				}
				if err := clearReasoningPreview(ctx, tx.Client(), j.Turn); err != nil {
					return err
				}
				if err := runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "model.end", ""); err != nil {
					return err
				}
				if progressSaved {
					return runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "progress", progress)
				}
				return nil
			})
		},
		OnToolOutput: func(id string, offset int64, chunk string) error {
			sequence := sequenceFor(id)
			if sequence == 0 {
				return nil
			}
			return s.Events.EmitRunning(context.WithoutCancel(ctx), j, "tool.output", host.PromptJSON(activity.ToolActivity{Call: sequence, Offset: offset, Delta: chunk}))
		},
		OnToolCall: func(call model.ToolCallContent) error {
			if questiontool.IsTool(call.ToolName) && state.StagedQuestionUsage == nil {
				state.StagedQuestionUsage = new(stepUsage)
			}
			if call.ToolName == msgcontract.FaceExpressionToolName || call.ToolName == msgcontract.SkipReplyToolName {
				return nil
			}
			if j.Tick != nil || questiontool.IsTool(call.ToolName) {
				return nil
			}
			sequence, err := s.Activity.RecordToolCall(ctx, j, call)
			if err == nil {
				toolCalls.Store(call.ToolCallID, sequence)
			}
			return err
		},
		AuthorizeTool: func(toolCtx context.Context, info model.ToolInfo, call model.ToolCall) error {
			if state.Complete {
				return errors.New("the run has already finished")
			}
			// Parallel reads do not participate in reply delivery.
			if role == roles.ResidentRole && (info.Name == msgcontract.SkipReplyToolName || info.Name == "clara__message__send") {
				stepHasSkipReply = stepHasSkipReply || info.Name == msgcontract.SkipReplyToolName
				stepHasMessageSend = stepHasMessageSend || info.Name == "clara__message__send"
				if stepHasSkipReply && stepHasMessageSend {
					return errors.New("choose either sending a message or skipping the reply in this step")
				}
			}
			if info.Name == msgcontract.SkipReplyToolName {
				if call.ID != lastLocalToolCall && !strings.HasPrefix(call.ID, lastLocalToolCall+"/") {
					return errors.New("clara__message__skip_reply must follow all other tool calls")
				}
				var in messaging.SkipReplyInput
				if err := json.Unmarshal([]byte(call.Input), &in); err != nil {
					return errors.New("invalid clara__message__skip_reply parameters")
				}
				input, err := s.Messages.LatestReplyInput(toolCtx, j)
				if err != nil {
					return err
				}
				if input == nil || stepReplyInput == nil || input.ID != stepReplyInput.ID || in.MessageID != chatlog.MessageReference(input) {
					return errors.New("clara__message__skip_reply requires the latest received message ID")
				}
				accepted, err := s.Messages.ReplyAccepted(toolCtx, j, state, input)
				if err != nil {
					return err
				}
				if accepted {
					return errors.New("a reply to this message has already been accepted")
				}
				return nil
			}
			if j.InPlanMode() {
				if err := plan.Exploration(toolCtx, info, call); err != nil {
					return err
				}
			}
			if j.Tick != nil && info.Effect != tool.EffectRead && TickToolMayNeedRecovery(call) {
				j.Tick.EffectStarted = true
			}
			if j.PlanID != "" && info.Name == "clara__plan__update" {
				return nil
			}
			if info.Effect == tool.EffectRead || terminal.IsTool(info.Name) || checkpoint.LocalTaskTool(info.Name) || questiontool.IsTool(info.Name) || info.Name == "clara__context__compress" || info.Name == "clara__context__fold" ||
				(info.Name == msgcontract.FaceExpressionToolName && info.Effect == tool.EffectInteraction) {
				return nil
			}
			if j.Tick != nil && !TickToolMayNeedRecovery(call) {
				return nil
			}
			state.Effects[call.ID] = true
			return s.Checkpoint.Save(ctx, j, state)
		},
		OnToolResult: func(result model.ToolResultContent) error {
			if result.ProviderExecuted {
				return nil
			}
			if state.Results == nil {
				return nil
			}
			if j.PrivateFilesUsed(imageViews.PrivateUsed.Load()) {
				state.PrivateImage = true
			}
			saved := model.ToolResultPart{ToolCallID: result.ToolCallID, Output: result.Result, ClientMetadata: result.ClientMetadata}
			state.SaveToolResult(saved)
			if result.ToolName == "codemode" {
				state.Script = nil
			}
			if desktops.Failure().Reason == device.DesktopOutcomeUnknown {
				return s.recordDesktopInterruption(ctx, j, state, sequenceFor(result.ToolCallID), result, stepUsage)
			}
			if j.Tick != nil {
				if err := s.checkTickTools(ctx, j, stepUsage, false); err != nil {
					return err
				}
			}
			switch result.ToolName {
			case "clara__message__send":
				state.RecordAcceptedReply(saved)
			case msgcontract.SkipReplyToolName:
				if result.StopTurn {
					state.Complete, state.Final = true, ""
				}
			}
			if sequence := sequenceFor(result.ToolCallID); sequence != 0 {
				return s.DB.Write(ctx, func(tx *ent.Tx) error {
					if err := checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, state); err != nil {
						return err
					}
					return activity.RecordToolResult(ctx, s.DB, tx, j, sequence, result)
				})
			}
			return s.Checkpoint.Save(ctx, j, state)
		},
		OnStepFinish: func(step core.StepResult) error {
			failure := desktops.Failure()
			desktops.ResetBatch()
			var waiting bool
			messages := checkpoint.PairedProviderTools(step.Messages)
			if state.PrivateImage {
				messages = redaction.RedactImageReasoning(messages, 0)
			}
			state.History = append(state.History, messages...)
			state.ClearStaged()
			var text strings.Builder
			for _, part := range step.Content {
				if value, ok := model.AsContentType[model.TextContent](part); ok {
					text.WriteString(value.Text)
				}
			}
			if !state.Complete && (!details || text.Len() > 0) {
				state.Final = text.String()
			}
			state.Complete = state.Complete || step.FinishReason == model.FinishReasonStop
			batch := questiontool.Collect(messages)
			if batch != nil && batch.Sync {
				state.PauseForQuestions(batch)
			}
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				if _, err := s.DB.LockAccount(ctx, tx, j.Account); err != nil {
					return err
				}
				if state.Runtime != nil && state.Runtime.WakeAt > 0 {
					pending, err := chats.HasWaitingInput(ctx, tx.Client(), j.Turn)
					if err != nil {
						return err
					}
					if pending {
						if err := s.wakeRuntime(ctx, tx, j, state.Runtime); err != nil {
							return err
						}
					} else if err := tx.Run.UpdateOneID(j.Turn).SetWakeAt(state.Runtime.WakeAt).Exec(ctx); err != nil {
						return err
					} else if j.PlanID != "" {
						if err := chats.PlanChanged(ctx, s.DB, tx, j.Conversation, j.Turn); err != nil {
							return err
						}
					}
				}
				if batch == nil && !state.Complete && (state.Runtime == nil || state.Runtime.WakeAt == 0) {
					var err error
					waiting, err = s.waitForDesktop(ctx, tx, j, state, failure)
					if err != nil {
						return err
					}
				}
				if err := checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, state); err != nil {
					return err
				}
				if batch != nil && !batch.Sync {
					if err := chats.PostQuestions(ctx, s.DB, tx, j, batch); err != nil {
						return err
					}
				}
				if err := accounting.RecordUsage(ctx, tx, j.Account, step.Usage); err != nil {
					return err
				}
				return nil
			}); err != nil {
				return err
			}
			if details && !state.Complete && !progressSaved && text.Len() > 0 {
				if err := s.Events.EmitRunning(ctx, j, "step.text", text.String()); err != nil {
					return err
				}
			}
			var marker string
			if details && state.Complete {
				marker = "final"
			}
			s.Log.DebugContext(ctx, "agent model step finished", "step", stepNumber, "duration", time.Since(stepStarted),
				"input_tokens", step.Usage.InputTokens, "output_tokens", step.Usage.OutputTokens)
			if err := s.Events.EmitRunning(ctx, j, "step", marker); err != nil {
				return err
			}
			if waiting || state.Runtime != nil && state.Runtime.WakeAt > 0 {
				return errSleeping
			}
			return nil
		},
	}
	if j.Suggest != nil {
		state.Suggestion = nil
		call.OnSuggestionSource = func(source *core.SuggestionSource) { state.Suggestion = source }
	}
	runtime.Bind(&call)
	questiontool.Bind(&call)
	result, err := engine.Stream(ctx, call)
	if steeringErr != nil {
		state.ModelReplayable = new(false)
	}
	return errors.Join(err, steeringErr, result.CompletionError())
}

func (s *Service) SaveReasoningText(ctx context.Context, tx *ent.Tx, j turnstate.Job, text string) error {
	const batchBytes = 16 << 10
	for len(text) > 0 {
		end := min(len(text), batchBytes)
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		if err := runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "reasoning.text", text[:end]); err != nil {
			return err
		}
		text = text[end:]
	}
	return nil
}
