package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/logging"
	"clara-cloud/internal/relay"
	"clara-code/pkg/core"
	"clara-code/pkg/core/prompt"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

type job struct {
	turn, conversation, account, title, kind, cwd string
	modelAlias, effort, retiredMode               string
	plan, temporary                               bool
	project                                       query.SidebarGroup
}

func (j job) inPlanMode() bool { return j.kind == "ordinary" && j.plan }

type checkpoint struct {
	PromptWindow     json.RawMessage `json:"-"`
	Temporary        bool            `json:",omitempty"`
	PendingMemory    []memoryChange  `json:",omitempty"`
	Rewrite          *contextRewrite `json:",omitempty"`
	ContextVersion   int64
	StagedFinal      bool
	History          []model.Message
	Staged           []model.Message
	Results          map[string]model.Message
	Effects          map[string]bool
	Final            string
	Complete         bool
	ReplyReminderFor int64 `json:",omitempty"`
}

func (s *Service) run(ctx context.Context, j job) error {
	conversation, err := s.Get(ctx, j.account, j.conversation)
	if err != nil {
		return err
	}
	j.temporary = conversation.Temporary != 0
	j.project, err = readProject(ctx, s.DB.Q, j.account, conversation.GroupID)
	if err != nil {
		return err
	}
	return s.execute(ctx, j, s.stream, nil)
}

func (s *Service) execute(ctx context.Context, j job, stream func(context.Context, job, *checkpoint, model.LanguageModel) error, checkCompletion func(context.Context, job, *checkpoint) error) error {
	ctx = logging.WithRunID(ctx, j.turn)
	state, err := s.begin(ctx, j)
	if err != nil {
		return err
	}
	if state == nil {
		return nil
	}
	j.temporary = j.temporary || state.Temporary
	if j.temporary {
		ctx = relay.WithoutRequestBodyLogging(ctx)
	}
	state.discardLegacyPrompt()
	if j.retiredMode == "" {
		if err := s.recoverQuestions(ctx, j, state); err != nil {
			if errors.Is(err, errQuestionPending) {
				s.Log.DebugContext(ctx, "agent run waiting for user input")
				return nil
			}
			return err
		}
	}
	if err := recoverDeliveries(ctx, s.DB, j.turn, state); err != nil {
		return err
	}
	if state.recoverPending() {
		return s.finish(ctx, j, state, "interrupted", "有操作已开始，但结果尚未确认。请核对设备或渠道状态，再发送新消息继续。")
	}
	if j.retiredMode != "" {
		detail := "持续目标已停用。"
		if j.retiredMode == "plan" {
			detail = "计划模式已停用。"
		}
		return s.finish(ctx, j, state, "stopped", detail)
	}
	if err := s.save(ctx, j, state); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if state.Complete {
			if checkCompletion != nil {
				if err := checkCompletion(ctx, j, state); err != nil {
					if errors.Is(err, errMessageNotSent) {
						return s.finish(ctx, j, state, "failed", err.Error())
					}
					return err
				}
				if !state.Complete {
					if err := s.save(ctx, j, state); err != nil {
						return err
					}
					continue
				}
			}
			finished, err := s.complete(ctx, j, state)
			if err != nil || finished {
				return err
			}
			continue
		}
		if _, err := s.receive(ctx, j, state); err != nil {
			return err
		}
		language, modelErr := s.languageModel(ctx, j.account, j.modelAlias, j.effort)
		if language == nil || modelErr != nil {
			s.Log.WarnContext(ctx, "agent model unavailable", "error_type", fmt.Sprintf("%T", modelErr))
			detail := "尚未配置模型。"
			if errors.Is(modelErr, relay.ErrModel) {
				detail = modelErr.Error()
			}
			return s.finish(ctx, j, state, "failed", detail)
		}
		if err := stream(ctx, j, state, language); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, errQuestionPending) {
				s.Log.DebugContext(ctx, "agent run waiting for user input")
				return nil
			}
			if state.recoverPending() {
				return s.finish(ctx, j, state, "interrupted", "有操作结果未知。请核对状态，再发送新消息继续。")
			}
			if errors.Is(err, ErrTokenQuota) {
				return s.finish(ctx, j, state, "failed", ErrTokenQuota.Error())
			}
			s.Log.WarnContext(ctx, "agent model or checkpoint failed", "error_type", fmt.Sprintf("%T", err))
			return s.finish(ctx, j, state, "failed", "运行未完成。请检查模型或服务状态后重试。")
		}
		state.Complete = true
		if err := s.save(ctx, j, state); err != nil {
			return err
		}
	}
}

func (s *Service) begin(ctx context.Context, j job) (*checkpoint, error) {
	var state *checkpoint
	var resumed bool
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		run, err := q.AgentRunForStart(ctx, j.turn)
		if err != nil {
			return err
		}
		if run.Blocked != 0 || (run.State != "queued" && run.State != "running") {
			return nil
		}
		if run.RetiredMode != j.retiredMode || (run.Paused != 0 && j.retiredMode == "") {
			return nil
		}
		if j.retiredMode == "" {
			waiting, err := q.AgentRunQuestionWaiting(ctx, j.turn)
			if err != nil || waiting != 0 {
				return err
			}
		}
		state, err = readRunCheckpoint(ctx, q, j.conversation, run.Checkpoint)
		if err != nil {
			return err
		}

		if run.State == "running" {
			resumed = true
			var pendingOperation string
			if state.Rewrite != nil {
				pendingOperation = state.Rewrite.Operation
			}
			if err := finishRunContextOperations(ctx, tx, j.conversation, j.turn, pendingOperation, "interrupted"); err != nil {
				return err
			}
			if err := clearReasoningPreview(ctx, tx, j.turn); err != nil {
				return err
			}
			return insertEvent(ctx, tx, j.conversation, j.turn, "resume", "已从检查点接续")
		}
		if err := q.StartAgentRun(ctx, j.turn); err != nil {
			return err
		}
		if j.temporary {
			state.Temporary = true
			if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
				return err
			}
		}
		return insertEvent(ctx, tx, j.conversation, j.turn, "state", "running")
	})
	if err == nil && state != nil {
		s.Log.DebugContext(ctx, "agent run started", "conversation_id", j.conversation, "kind", j.kind, "resumed", resumed)
	}
	return state, err
}

func readRunCheckpoint(ctx context.Context, q *query.Queries, owner string, raw []byte) (*checkpoint, error) {
	working, err := q.AgentWorkingContext(ctx, owner)
	if err != nil {
		return nil, err
	}
	state := &checkpoint{}
	if len(raw) > 0 {
		err = json.Unmarshal(raw, state)
	} else {
		err = json.Unmarshal(working.History, &state.History)
	}
	if err != nil {
		return nil, err
	}
	state.ContextVersion, state.PromptWindow = working.Version, working.PromptWindow
	return state, nil
}

var (
	toolNotDispatched  = prompts.MustRender("tool-not-dispatched", nil)
	toolOutcomeUnknown = prompts.MustRender("tool-outcome-unknown", nil)
)

func (state *checkpoint) recoverPending() bool {
	var toolResults model.Message
	toolResults.Role = model.MessageRoleTool
	unknown, hasCalls := false, false
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted {
				continue
			}
			hasCalls = true
			if result, exists := state.Results[call.ToolCallID]; exists {
				toolResults.Content = append(toolResults.Content, result.Content...)
				continue
			}
			detail := toolNotDispatched
			if state.Effects[call.ToolCallID] {
				unknown = true
				detail = toolOutcomeUnknown
			}
			toolResults.Content = append(toolResults.Content, model.ToolResultPart{ToolCallID: call.ToolCallID,
				Output: model.ToolResultOutputContentError{Error: errors.New(detail)}})
		}
	}
	if hasCalls && (len(state.Results) > 0 || unknown) {
		state.History = append(state.History, state.Staged...)
		state.History = append(state.History, toolResults)
	} else if len(state.Staged) > 0 && !hasCalls && state.StagedFinal {
		state.Final = ""
		// The model finished a text-only step before the step checkpoint.
		for _, message := range state.Staged {
			for _, part := range message.Content {
				if text, ok := model.AsMessagePart[model.TextPart](part); ok {
					state.Final += text.Text
				}
			}
		}
		if state.Final != "" {
			state.History = append(state.History, state.Staged...)
			state.Complete = true
		}
	}
	state.Staged, state.Results, state.Effects, state.StagedFinal = nil, nil, nil, false
	return unknown
}

func writeCheckpoint(ctx context.Context, tx *sql.Tx, turn string, state *checkpoint) error {
	persisted := *state
	persisted.ContextVersion++
	raw, err := json.Marshal(&persisted)
	if err != nil {
		return err
	}
	if len(raw) > core.MaxStateBytes || len(state.PromptWindow) > core.MaxContextStateBytes {
		return fmt.Errorf("agent context limit exceeded")
	}
	q := query.New(tx)
	count, err := q.UpdateTurnCheckpoint(ctx, query.UpdateTurnCheckpointParams{ID: turn, Checkpoint: raw})
	if err != nil {
		return err
	}
	if count == 0 {
		count, err = q.UpdateResidentRunCheckpoint(ctx, query.UpdateResidentRunCheckpointParams{ID: turn, Checkpoint: raw})
		if err != nil {
			return err
		}
	}
	if count == 0 {
		return context.Canceled
	}
	history, err := json.Marshal(state.History)
	if err != nil {
		return err
	}
	n, err := q.UpdateAgentWorkingContext(ctx, query.UpdateAgentWorkingContextParams{
		History: history, PromptWindow: state.PromptWindow, RunID: turn, ExpectedVersion: state.ContextVersion,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrBusy
	}
	state.ContextVersion++
	return nil
}

func (s *Service) save(ctx context.Context, j job, state *checkpoint) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error { return writeCheckpoint(ctx, tx, j.turn, state) })
}

func withAttachments(body, raw, root string) (string, error) {
	files, err := decodeVisibleAttachments(raw, root)
	if err != nil {
		return "", err
	}
	for _, file := range files {
		body += "\nAttachment: " + (agentfs.Target{Scheme: "local", Path: agentfs.SpaceRoot + file.Path}).String()
	}
	return body, nil
}

type messageHeader struct {
	id, event, channel string
	createdAt          int64
}

func (header messageHeader) forConversation() messageHeader {
	switch header.event {
	case "user":
		header.channel = "web"
	case "clara":
		header.channel = "internal"
	case "channel":
	default:
		header.channel = ""
	}
	return header
}

func (header messageHeader) prepend(body string) string {
	if header.channel == "" {
		return body
	}
	messageID, _ := json.Marshal(header.id)
	timestamp := time.UnixMilli(header.createdAt).UTC().Format(time.RFC3339Nano)
	return fmt.Sprintf("[channel=%s message_id=%s timestamp=%s event=%s]\n%s", header.channel, messageID, timestamp, header.event, body)
}

func (s *Service) receive(ctx context.Context, j job, state *checkpoint) ([]model.Message, error) {
	root := workspaceRoot(j.project)
	params := query.AgentPendingRunInputsParams{RunID: j.turn, ProjectWorkspace: flag(root != "")}
	// Read blobs outside the conversation write transaction. Other writers may
	// lock the files database before the conversation database.
	rows, err := s.DB.Q.AgentPendingRunInputs(ctx, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	memory, err := s.readMemoryChange(ctx, j, state)
	if err != nil {
		return nil, err
	}
	var input []model.Message
	var next checkpoint
	err = s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		delivered, err := q.AgentHasDeliveredInput(ctx, j.turn)
		if err != nil {
			return err
		}
		pending, err := q.AgentPendingRunInputs(ctx, params)
		if err != nil {
			return err
		}
		// Only deliver inputs already present when the memory was read. A later
		// receive will snapshot memory before delivering any newer input.
		seen := make(map[string]bool, len(rows))
		for _, row := range rows {
			seen[row.ID] = true
		}
		var ids []string
		bytes := 0
		for _, row := range pending {
			if !seen[row.ID] {
				break
			}
			body, rawFiles := row.Body, row.Attachments
			size := len(body) + len(rawFiles) + len(row.QuestionQuote)
			if len(ids) > 0 && bytes+size > 128<<10 {
				break
			}
			bytes += size
			if row.ReplyTo != "" && row.ID == approvalMessageID(j.conversation, row.ReplyTo) {
				proposal, ok := ParseProposal(row.QuotedBody)
				if !ok {
					return ErrInvalid
				}
				body += "\n\nImplement the following approved plan:\n\n" + proposal.Markdown
			} else if row.QuestionQuote != "" {
				body = withQuestionQuote(body, row.QuestionQuote)
			} else if row.QuotedBody != "" {
				chars := []rune(row.QuotedBody)
				body = "Replying to the following message:\n" + string(chars[:min(1000, len(chars))]) + "\n\n" + body
			}
			body, err = withAttachments(body, rawFiles, root)
			if err != nil {
				return err
			}
			header := messageHeader{id: row.ID, event: row.Role, channel: row.ChannelID, createdAt: row.CreatedAt}
			if j.kind == "ordinary" {
				header = header.forConversation()
			}
			message := model.NewUserMessage(header.prepend(body))
			message.Metadata = &model.MessageMetadata{Kind: "user", TurnID: j.turn}
			if delivered != 0 {
				message.Metadata.Kind = "steering"
			}
			input = append(input, message)
			ids = append(ids, row.ID)
		}
		if len(ids) == 0 {
			return nil
		}
		next = *state
		next.Complete = false
		if memory != nil {
			next.PendingMemory = append(slices.Clone(next.PendingMemory), *memory)
		}
		next.History = append(next.History, input...)
		for _, id := range ids {
			if err := q.DeliverAgentResidentEvent(ctx, query.DeliverAgentResidentEventParams{ID: id, RunID: j.turn}); err != nil {
				return err
			}
			if err := q.MarkAgentResidentMessageRead(ctx, query.MarkAgentResidentMessageReadParams{EventID: id, RunID: j.turn}); err != nil {
				return err
			}
			if err := q.DeliverAgentRunInput(ctx, query.DeliverAgentRunInputParams{TurnID: j.turn, MessageID: id}); err != nil {
				return err
			}
			if err := q.DeliverAgentSubmission(ctx, id); err != nil {
				return err
			}
		}
		return writeCheckpoint(ctx, tx, j.turn, &next)
	})
	if err != nil {
		return nil, err
	}
	if len(input) > 0 {
		*state = next
	}
	return input, nil
}

func (s *Service) assembleTools(j job) ([]tool.Tool, func() string) {
	var workspace atomic.Value
	root := workspaceRoot(j.project)
	workspace.Store(agentfs.WorkspaceCwd(j.cwd, root))
	cwd := func() string { return workspace.Load().(string) }
	remote := j.kind == "clara" && root == ""
	workspaceOptions := j.workspaceOptions()
	files := agentfs.Files{Store: s.Blobs, Devices: s.Devices, Account: j.account, LocalRoot: root, CwdSource: cwd,
		RemoteAllowed: remote, WorkspaceOptions: workspaceOptions}
	tools := files.Tools().All()
	namespace := agentfs.Namespace{Store: s.Blobs, Account: j.account, Root: root, WorkspaceOptions: workspaceOptions}
	tools = append(tools, agentfs.CommandToolWithNamespace(namespace, s.Devices, cwd, remote), s.searchTool(j.account, j.conversation),
		s.workspaceTool(j, cwd, func(value string) { workspace.Store(value) }))
	if j.memoryAllowed() {
		tools = append(tools, s.memoryTools(j.account)...)
	}
	if j.kind == "clara" {
		tools = append(tools, s.Clara.messagingTools(j, cwd)...)
	} else {
		tools = append(tools, s.sendFileTool(j, cwd))
	}
	tools = append(tools, s.faceExpressionTool(j))
	if s.Speech != nil && s.Speech.Enabled() {
		tools = append(tools, s.speechTool(j))
	}
	plan := persistentPlan{s: s, j: j}
	tools = append(tools, tool.GetPlan(plan), tool.UpdatePlan(plan))
	if j.kind == "ordinary" && !j.temporary {
		tools = append(tools, s.goalTools(j)...)
	}
	if j.inPlanMode() {
		tools = tool.PlanTools(tools)
	}
	return tools, cwd
}

func (s *Service) stream(ctx context.Context, j job, state *checkpoint, language model.LanguageModel) error {
	return s.streamConversation(ctx, j, state, language, codingRole)
}

func (s *Service) streamConversation(ctx context.Context, j job, state *checkpoint, language model.LanguageModel, role agentRole) error {
	if root := workspaceRoot(j.project); root != "" {
		if err := s.Blobs.Mkdir(ctx, j.account, root, 0755, true); err != nil {
			return err
		}
	}
	tools, cwd := s.assembleTools(j)
	return s.streamModel(ctx, j, state, language, tools, cwd, role)
}

func (s *Service) appendRunTools(ctx context.Context, j job, tools []tool.Tool, language model.LanguageModel, editor *contextEditor, tasks *tool.TaskScope, stepUsage *model.Usage) []tool.Tool {
	if j.kind == "ordinary" {
		tools = append(tools, s.questionTool(ctx, j, stepUsage))
	}
	tools = append(tools, editor.tools(language)...)
	if !j.inPlanMode() {
		tools = append(tools, tool.SpawnAgent(tasks), tool.RunTask(tasks), tool.SendMessage(tasks), tool.FollowupTask(tasks),
			tool.WaitAgent(tasks), tool.ListAgents(tasks), tool.CloseAgent(tasks), tool.InterruptAgent(tasks))
	}
	return tools
}

func (s *Service) streamModel(ctx context.Context, j job, state *checkpoint, language model.LanguageModel, tools []tool.Tool, cwd func() string, role agentRole) error {
	details := role == codingRole
	var stepUsage model.Usage
	var currentPrompt requestPrompt
	var nextWindow json.RawMessage
	var childMemory atomic.Pointer[memoryChange]
	var automaticOperation string
	compactionModel := contextCompactionModel{LanguageModel: language, start: func(ctx context.Context) error {
		var err error
		automaticOperation, err = s.startRunContextOperation(ctx, j, "compress")
		return err
	}}
	editor := &contextEditor{
		persist: func(rewrite *contextRewrite) error {
			next := *state
			next.Rewrite = rewrite
			if err := s.save(ctx, j, &next); err != nil {
				return err
			}
			*state = next
			return nil
		},
		compress: func(ctx context.Context, history []model.Message) ([]model.Message, error) {
			result, err := currentPrompt.prepare(ctx, language, history, state.PromptWindow, true)
			return result.History, err
		},
		start: func(ctx context.Context, action string) (string, error) {
			return s.startRunContextOperation(ctx, j, action)
		},
		fail: func(operation string) error {
			return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
				return finishContextOperation(ctx, tx, j.conversation, operation, "failed")
			})
		},
	}
	if state.Rewrite != nil {
		editor.replacement = state.Rewrite.History
		editor.prefix = state.Rewrite.Prefix
	}
	var steeringErr error
	drain := func() []model.Message {
		if steeringErr != nil || state.Complete {
			return nil
		}
		var input []model.Message
		input, steeringErr = s.receive(ctx, j, state)
		return input
	}
	var tasks *tool.TaskScope
	if !j.inPlanMode() {
		childFiles := agentfs.Files{Store: s.Blobs, Devices: s.Devices, Account: j.account, LocalRoot: workspaceRoot(j.project),
			Cwd: "local:///mnt/space", WorkspaceOptions: j.workspaceOptions()}.Tools()
		childTools := []tool.Tool{childFiles.Read(), childFiles.List(), childFiles.Stat(), childFiles.Instructions(), childFiles.Grep(), childFiles.Glob(), s.searchTool(j.account, j.conversation)}
		if j.memoryAllowed() {
			childTools = append(childTools, s.memoryTools(j.account)...)
		}
		names := make([]string, 0, len(childTools))
		for _, item := range childTools {
			names = append(names, item.Info().Name)
		}
		manager := tool.NewTaskManager(func(_ context.Context, spec tool.TaskSpec, _ *tool.TaskScope) (tool.TaskSetup, error) {
			if spec.Role != "researcher" || spec.Model != "" || spec.Reasoning != "" || spec.ResumeSessionID != "" {
				return tool.TaskSetup{}, ErrInvalid
			}
			memory := childMemory.Load()
			return tool.TaskSetup{Model: language, Tools: childTools, PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
				childPrompt, err := s.modelPrompt(ctx, j, researcherRole, "local:///mnt/space", childTools, nil)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				if memory != nil {
					childPrompt.memory = []memoryChange{*memory}
				}
				result, err := childPrompt.prepare(ctx, language, step.Messages, step.ContextState, false)
				return ctx, result, err
			}}, nil
		}, 3, 1)
		tasks = manager.Scope(ctx, j.turn, tool.ScopeOptions{AllowedTools: names, History: func() []model.Message { return append([]model.Message(nil), state.History...) },
			Publish: func(ctx context.Context, info tool.TaskInfo) error {
				return s.emitRunning(ctx, j, "task", info.Name+" · "+info.Status)
			}})
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = tasks.Close(cleanup)
		}()
	}
	tools = s.appendRunTools(ctx, j, tools, language, editor, tasks, &stepUsage)
	engine := core.NewAgent(language, core.WithTools(tools...), core.WithMaxSteps(40))
	var options model.ProviderOptions
	if j.effort != "" {
		options.ReasoningEffort = model.ReasoningEffortOption(model.ReasoningEffort(j.effort))
	}
	toolCalls := make(map[string]int64)
	progressSaved := false
	var reasoning *relay.ReasoningCapture
	var stepNumber int
	var stepStarted time.Time
	stopPreview := func() {}
	defer func() { stopPreview() }()
	_, err := engine.Stream(ctx, core.AgentStreamCall{
		ProviderOptions: options,
		Messages:        state.History,
		Steer:           drain,
		OnStepStart: func(step int) error {
			stepNumber, stepStarted = step, time.Now()
			s.Log.DebugContext(ctx, "agent model step started", "step", step)
			return nil
		},
		PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			if steeringErr != nil {
				return ctx, core.PrepareStepResult{}, steeringErr
			}
			if s.QuotaTokensPerMonth > 0 {
				used, err := monthUsage(ctx, s.DB, j.account)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				if used >= s.QuotaTokensPerMonth {
					return ctx, core.PrepareStepResult{}, ErrTokenQuota
				}
			}
			history, rewritten := editor.prepare(step.Messages)
			p, err := s.modelPrompt(ctx, j, role, cwd(), tools, tasks)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			window := state.PromptWindow
			if j.memoryAllowed() {
				prior := memoryFromWindow(window)
				p.memory = translateMemoryChanges(state.PendingMemory, len(step.Messages)-len(history))
				memory := prior
				if len(p.memory) > 0 {
					memory = p.memory[len(p.memory)-1]
				}
				if rewritten && prior.Digest != "" && (len(p.memory) == 0 || p.memory[0].At > 0) {
					p.memory = append([]memoryChange{prior}, p.memory...)
				}
				if memory.Digest == "" {
					childMemory.Store(nil)
				} else {
					memory.At = 0
					childMemory.Store(&memory)
				}
			}
			currentPrompt = p
			// Tools run after the assembled window is saved. Their context rewrites
			// must use the saved anchors rather than replaying pending changes.
			currentPrompt.memory = nil
			p.compactionModel = compactionModel
			if rewritten {
				window = nil
			}
			result, err := p.prepare(ctx, language, history, window, false)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			if result.History == nil && rewritten {
				result.History = history
			}
			if result.History != nil {
				editor.observe(result.History)
			}
			nextWindow = result.ContextState
			if details {
				stopPreview()
				if err := s.emitRunning(ctx, j, "model.start", ""); err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				ctx, reasoning = relay.CaptureReasoning(ctx)
				stopPreview = s.watchReasoningPreview(ctx, j, reasoning)
			}
			return ctx, result, nil
		},
		OnHistory: func(history []model.Message) error {
			var toolOperation string
			if state.Rewrite != nil {
				toolOperation = state.Rewrite.Operation
			}
			next := *state
			next.Rewrite, next.History, next.PromptWindow = nil, history, nextWindow
			next.PendingMemory = nil
			if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
				if err := writeCheckpoint(ctx, tx, j.turn, &next); err != nil {
					return err
				}
				for _, operation := range []string{toolOperation, automaticOperation} {
					if operation != "" {
						if err := finishContextOperation(ctx, tx, j.conversation, operation, "completed"); err != nil {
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
			if bytes.Equal(state.PromptWindow, window) && len(state.PendingMemory) == 0 {
				return nil
			}
			next := *state
			next.PromptWindow, next.PendingMemory = window, nil
			if err := s.save(ctx, j, &next); err != nil {
				return err
			}
			*state = next
			return nil
		},
		OnChunk: func(part model.StreamPart) error {
			if part.Type == model.StreamPartTypeFinish {
				stepUsage = part.Usage
				state.StagedFinal = part.FinishReason == model.FinishReasonStop
			}
			if details && part.Type == model.StreamPartTypeTextDelta && part.Delta != "" {
				return s.emitRunning(ctx, j, "text.delta", part.Delta)
			}
			return nil
		},
		OnModelMessages: func(messages []model.Message) error {
			state.Staged, state.Results, state.Effects = messages, make(map[string]model.Message), make(map[string]bool)
			clear(toolCalls)
			var progress string
			if details {
				stopPreview()
				if !state.StagedFinal {
					progress = toolProgress(messages)
				}
			}
			progressSaved = progress != ""
			return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
				if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
					return err
				}
				if err := recordContextUsage(ctx, tx, j, stepUsage); err != nil {
					return err
				}
				if !details {
					return nil
				}
				if reasoning != nil {
					if err := saveReasoningText(ctx, tx, j, reasoning.Text()); err != nil {
						return err
					}
				}
				if err := clearReasoningPreview(ctx, tx, j.turn); err != nil {
					return err
				}
				if err := insertEvent(ctx, tx, j.conversation, j.turn, "model.end", ""); err != nil {
					return err
				}
				if progressSaved {
					return insertEvent(ctx, tx, j.conversation, j.turn, "progress", progress)
				}
				return nil
			})
		},
		OnToolCall: func(call model.ToolCallContent) error {
			if call.ToolName == faceExpressionToolName || call.ToolName == finishSilentlyToolName {
				return nil
			}
			if !details {
				return s.emitRunning(ctx, j, "tool", call.ToolName)
			}
			if call.ToolName == questionToolName {
				return nil
			}
			sequence, err := s.recordToolCall(ctx, j, call)
			if err == nil {
				toolCalls[call.ToolCallID] = sequence
			}
			return err
		},
		AuthorizeTool: func(toolCtx context.Context, info model.ToolInfo, call model.ToolCall) error {
			if state.Complete {
				return errors.New("the run has already finished")
			}
			if j.inPlanMode() {
				return tool.PlanOnly(toolCtx, info, call)
			}
			if info.Effect == tool.EffectRead || info.Name == questionToolName || info.Name == "compress_context" || info.Name == "fold_context" ||
				(info.Name == faceExpressionToolName && info.Effect == tool.EffectInteraction) {
				return nil
			}
			state.Effects[call.ID] = true
			return s.save(ctx, j, state)
		},
		OnToolResult: func(result model.ToolResultContent) error {
			if result.ToolName == questionToolName && result.ClientMetadata == pendingQuestionResult {
				return errQuestionPending
			}
			if state.Results == nil {
				return nil
			}
			state.Results[result.ToolCallID] = model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
				model.ToolResultPart{ToolCallID: result.ToolCallID, Output: result.Result, ClientMetadata: result.ClientMetadata},
			}}
			if result.ToolName == finishSilentlyToolName && result.StopTurn {
				// Checkpoint completion with the result so a restart can finish the run.
				state.Complete, state.Final = true, ""
			}
			if sequence := toolCalls[result.ToolCallID]; details && sequence != 0 {
				return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
					if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
						return err
					}
					return recordToolResult(ctx, tx, j, sequence, result)
				})
			}
			return s.save(ctx, j, state)
		},
		OnStepFinish: func(step core.StepResult) error {
			state.History = append(state.History, step.Messages...)
			state.Staged, state.Results, state.Effects, state.StagedFinal = nil, nil, nil, false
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
			if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
				if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
					return err
				}
				if err := recordUsage(ctx, tx, j.account, step.Usage); err != nil {
					return err
				}
				if j.kind == "ordinary" {
					return chargeGoal(ctx, tx, j.conversation, step.Usage)
				}
				return nil
			}); err != nil {
				return err
			}
			if details && !state.Complete && !progressSaved && text.Len() > 0 {
				if err := s.emitRunning(ctx, j, "step.text", text.String()); err != nil {
					return err
				}
			}
			var marker string
			if details && state.Complete {
				marker = "final"
			}
			s.Log.DebugContext(ctx, "agent model step finished", "step", stepNumber, "duration", time.Since(stepStarted),
				"input_tokens", step.Usage.InputTokens, "output_tokens", step.Usage.OutputTokens)
			return s.emitRunning(ctx, j, "step", marker)
		},
	})
	return errors.Join(err, steeringErr)
}

func saveReasoningText(ctx context.Context, tx *sql.Tx, j job, text string) error {
	if text == "" {
		return nil
	}
	remaining, err := remainingReasoningBytes(ctx, tx, j.turn)
	if err != nil {
		return err
	}
	if remaining > 0 {
		text, _ = clipActivity(text, remaining)
		if text != "" {
			return insertEvent(ctx, tx, j.conversation, j.turn, "reasoning.text", text)
		}
	}
	return nil
}

func (s *Service) complete(ctx context.Context, j job, state *checkpoint) (bool, error) {
	var done bool
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		done = true
		return finishTurn(ctx, tx, j, state, "completed", "")
	})
	if err == nil {
		s.Log.DebugContext(ctx, "agent run finished", "status", "completed")
	}
	return done, err
}

func (s *Service) finish(ctx context.Context, j job, state *checkpoint, status, detail string) error {
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := s.DB.Transaction(write, func(tx *sql.Tx) error {
		return finishTurn(write, tx, j, state, status, detail)
	})
	if err == nil {
		s.Log.DebugContext(ctx, "agent run finished", "status", status)
	}
	return err
}

func finishTurn(ctx context.Context, tx *sql.Tx, j job, state *checkpoint, status, detail string) error {
	if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
		return err
	}
	operationStatus := status
	if status == "completed" {
		operationStatus = "interrupted"
	}
	if err := finishRunContextOperations(ctx, tx, j.conversation, j.turn, "", operationStatus); err != nil {
		return err
	}
	q := query.New(tx)
	residentIdentity, err := q.AgentResidentIdentityExists(ctx, j.conversation)
	if err != nil {
		return err
	}
	resident := residentIdentity != 0
	if state.Final != "" && !resident {
		isProposal := false
		if j.inPlanMode() && status == "completed" {
			_, isProposal = ParseProposal(state.Final)
		}
		err := q.InsertAgentAnswer(ctx, query.InsertAgentAnswerParams{
			ID: j.turn + ":answer", ConversationID: j.conversation, TurnID: j.turn,
			Role: "assistant", Body: state.Final, CreatedAt: now(), PlanProposal: flag(isProposal),
		})
		if err != nil {
			return err
		}
		if status == "completed" && strings.TrimSpace(state.Final) != "" {
			input, err := q.AgentConversationTitleInput(ctx, query.AgentConversationTitleInputParams{
				TurnID: j.turn, ConversationID: j.conversation,
			})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				if err := q.SetAgentConversationTitleReply(ctx, query.SetAgentConversationTitleReplyParams{
					TurnID: j.turn, ConversationID: j.conversation, MessageID: input,
				}); err != nil {
					return err
				}
			}
		}
	}

	if err := q.FinishAgentRun(ctx, query.FinishAgentRunParams{State: status, Error: detail, FinishedAt: now(), ID: j.turn}); err != nil {
		return err
	}
	if status == "completed" && resident {
		if err := q.ClearResidentRunCheckpoint(ctx, j.turn); err != nil {
			return err
		}
	}
	if err := q.AdvanceAgentStreamFloor(ctx, query.AdvanceAgentStreamFloorParams{TurnID: j.turn, ID: j.conversation}); err != nil {
		return err
	}
	if err := q.ClearAgentRunDeltas(ctx, j.turn); err != nil {
		return err
	}
	if status != "completed" && (status != "stopped" || j.retiredMode != "goal") {
		if err := q.PauseAgentQueue(ctx, j.conversation); err != nil {
			return err
		}
	}
	if err := finishDelegations(ctx, tx, j.turn, status, state.Final, detail); err != nil {
		return err
	}
	if err := cancelSynchronousQuestions(ctx, tx, j); err != nil {
		return err
	}
	if err := releaseInputs(ctx, tx, j); err != nil {
		return err
	}
	return insertEvent(ctx, tx, j.conversation, j.turn, "state", status)
}

func modelCompactor(language model.LanguageModel) prompt.Compactor {
	compact := prompt.Compactor{BudgetBytes: 1 << 20}
	if limits, ok := language.(interface {
		ModelLimits() (int64, int64, []string)
	}); ok {
		window, output, _ := limits.ModelLimits()
		if window > 0 {
			compact.BudgetBytes = 0
			compact.BudgetTokens = window - output
			compact.TriggerTokens = max(1, window-window/10)
		}
		if projection, ok := language.(interface {
			Project([]model.Message) []model.Message
		}); ok {
			compact.Project = projection.Project
		}
	}
	return compact
}
