package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"clara/internal/accounttimezone"
	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/run"
	"clara/internal/relay"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/model/schema"
)

const (
	contextPageSize    = 50
	contextDetailLimit = 16 << 10
	contextPartLimit   = 128
)

var ErrContextChanged = apperror.New("context_changed", "Context changed. Refresh to view it.")

type ContextInspection struct {
	Version, InspectedAt, MessageCount                   int64
	Before                                               *int64
	ModelAlias, ReasoningEffort, Mode                    string
	ContextWindow, OutputLimit                           int64
	CompactionThresholdTokens, CompactionThresholdBytes  int64
	InputTokens, PromptTokens, ToolTokens, HistoryTokens int64
	Active, WillCompact, HasHandoff, Truncated           bool
	PromptSections                                       []ContextPromptSection
	Messages                                             []ContextMessage
	Tools                                                []ContextTool
	Usage                                                *ContextUsage
	activeState                                          string
}

type ContextPromptSection struct {
	Kind, Source, Scope, Role, Text string
	Characters                      int64
	Truncated                       bool
}

type ContextMessage struct {
	Index      int64
	Role, Kind string
	Parts      []ContextPart
	Truncated  bool
}

type ContextPart struct {
	Kind, Text, ToolName, CallID, Status, MediaType, Filename string
	Truncated                                                 bool
}

type ContextTool struct {
	Name, Description, InputSchema string
	Truncated                      bool
}

func (s *Service) InspectContext(ctx context.Context, account, conversation string, choice *ModelSelection, before, version *int64) (ContextInspection, error) {
	return s.inspectContext(ctx, account, conversation, choice, before, version, false)
}

func (s *Service) InspectContextSummary(ctx context.Context, account, conversation string, choice *ModelSelection) (ContextInspection, error) {
	return s.inspectContext(ctx, account, conversation, choice, nil, nil, true)
}

func (s *Service) inspectContext(ctx context.Context, account, conversation string, choice *ModelSelection, before, version *int64, summaryOnly bool) (ContextInspection, error) {
	var inspection ContextInspection
	if conversation == "" || (before == nil) != (version == nil) || before != nil && *before < 2 {
		return inspection, ErrInvalid
	}
	j, state, err := s.readContextInspection(ctx, account, conversation, before, version, &inspection)
	if err != nil {
		return ContextInspection{}, err
	}
	refs, err := s.modelMessageReferences(ctx, j, state.History)
	if err != nil {
		return ContextInspection{}, err
	}
	if summaryOnly {
		inspection.MessageCount = int64(len(state.History))
	} else if before != nil {
		zone, err := accounttimezone.Read(ctx, s.DB.Client, j.account)
		if err != nil {
			return ContextInspection{}, err
		}
		if err := inspection.setMessagePage(refs.project(state.History, zone), before); err != nil {
			return ContextInspection{}, err
		}
	}
	if before != nil {
		return inspection, nil
	}

	explicitChoice := choice != nil && !inspection.Active
	if explicitChoice {
		j.modelAlias, j.effort = choice.Alias, choice.Effort
	}
	language, err := s.inspectionModel(ctx, &j, explicitChoice)
	if err != nil {
		return ContextInspection{}, err
	}
	inspection.ModelAlias, inspection.ReasoningEffort = j.modelAlias, j.effort
	role := codingRole
	inspection.Mode = string(prompt.Execute)
	if j.kind == "clara" {
		role = residentRole
	} else if j.inPlanMode() {
		inspection.Mode = string(prompt.Plan)
	}
	tools, cwd := s.assembleTools(j)
	tools = newImageViewSession(s.runWorkspaceFiles(j, cwd), s.ImageReferenceSecrets, j.conversation, "").appendTool(tools, language)
	tools = s.appendRunTools(ctx, j, tools, language, &contextEditor{}, nil, new(model.Usage))
	if role == residentRole && inspection.activeState == "running" && !state.Complete {
		input, err := s.Clara.latestReplyInput(ctx, j)
		if err != nil {
			return ContextInspection{}, err
		}
		accepted, err := s.Clara.replyAccepted(ctx, j, state, input)
		if err != nil {
			return ContextInspection{}, err
		}
		if input != nil && !accepted {
			tools = append(tools, skipReplyTool())
		}
	}
	access, err := s.activeKnowledgeAccess(ctx, j)
	if err != nil {
		return ContextInspection{}, err
	}
	p, err := s.modelPrompt(ctx, j, role, cwd(), tools, nil)
	if err != nil {
		return ContextInspection{}, err
	}
	if err := s.appendKnowledgePrompt(ctx, j, &p, access); err != nil {
		return ContextInspection{}, err
	}
	p.memory = state.PendingMemory
	if inspection.activeState != "running" {
		change, err := s.readMemoryChange(ctx, j, state)
		if err != nil {
			return ContextInspection{}, err
		}
		if change != nil {
			p.memory = append(p.memory, *change)
		}
	}
	window, _ := prompt.LoadWindow(state.PromptWindow)
	p.memory, err = s.restorePromptMemory(ctx, j, &window, p.memory)
	if err != nil {
		return ContextInspection{}, err
	}
	request, next, err := p.prepareWindow(state.History, window)
	if err != nil {
		return ContextInspection{}, err
	}
	definitions := make([]model.ToolInfo, 0, len(p.tools))
	for _, tool := range p.tools {
		definitions = append(definitions, tool.Info())
	}
	if !summaryOnly {
		if err := inspection.setMessagePage(refs.project(state.History, p.timezone), nil); err != nil {
			return ContextInspection{}, err
		}
		if err := inspection.setPromptPreviews(p, next, definitions); err != nil {
			return ContextInspection{}, err
		}
	}
	if err := inspection.setUsageEstimates(p.withLive(refs.project(withoutLegacyFinishCalls(request), p.timezone)), definitions, language); err != nil {
		return ContextInspection{}, err
	}
	return inspection, nil
}

func (s *Service) readContextInspection(ctx context.Context, account, conversation string, before, version *int64, inspection *ContextInspection) (job, *checkpoint, error) {
	var j job
	var working *ent.AgentContext
	var runningCheckpoint []byte
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		selected, err := ownedConversation(ctx, client, account, conversation)
		if err != nil {
			return err
		}
		working, err = workingContext(ctx, client, conversation)
		if err != nil {
			return err
		}
		if version != nil && *version != working.Version {
			return ErrContextChanged
		}
		inspection.Version = working.Version
		if before != nil {
			return nil
		}
		inspection.InspectedAt = now()
		j = job{conversation: conversation, account: account, title: selected.Title, kind: string(selected.Kind), cwd: selected.Cwd,
			modelAlias: selected.ModelAlias, effort: selected.ReasoningEffort, plan: selected.PlanMode, temporary: selected.Temporary,
			temporaryPersonalization: selected.TemporaryPersonalization}
		j.project, err = readProject(ctx, client, account, selected.GroupID)
		if err != nil {
			return err
		}
		active, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation), activeRunState(), run.BackgroundTickEQ(false)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if active != nil {
			inspection.Active = true
			inspection.activeState = string(active.State)
			j.turn, j.modelAlias, j.effort = active.ID, active.ModelAlias, active.ReasoningEffort
			j.planID = active.PlanID
			if active.PlanMode != nil {
				j.plan = *active.PlanMode
			}
			if active.State == run.StateRunning || active.State == run.StateStopping {
				runningCheckpoint = active.Checkpoint
			}
		}
		inspection.Usage, err = readLatestContextUsage(ctx, client, conversation)
		return err
	})
	if err != nil {
		return j, nil, err
	}
	state := &checkpoint{PromptWindow: working.PromptWindow}
	if len(runningCheckpoint) > 0 {
		var pending struct {
			PendingMemory            []memoryChange
			Temporary                bool
			TemporaryPersonalization *bool
			Complete                 bool
			ReplyAcceptedFor         *int64
		}
		if err := json.Unmarshal(runningCheckpoint, &pending); err != nil {
			return j, nil, err
		}
		state.PendingMemory = pending.PendingMemory
		state.Complete, state.ReplyAcceptedFor = pending.Complete, pending.ReplyAcceptedFor
		if pending.Temporary {
			j.temporary, j.temporaryPersonalization = true, pending.TemporaryPersonalization
		}
	}
	if err := json.Unmarshal(working.History, &state.History); err != nil {
		return j, nil, err
	}
	state.discardLegacyPrompt()
	return j, state, nil
}

func (s *Service) inspectionModel(ctx context.Context, j *job, explicit bool) (model.LanguageModel, error) {
	if s.SelectModel != nil {
		alias, err := s.SelectModel(ctx, nil, j.modelAlias, j.effort)
		if errors.Is(err, relay.ErrModel) && !explicit && j.effort != "" {
			alias, err = s.SelectModel(ctx, nil, j.modelAlias, "")
			if err == nil {
				j.effort = ""
			}
		}
		if errors.Is(err, relay.ErrModel) {
			j.modelAlias, j.effort = "", ""
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		j.modelAlias = alias
	}
	language, err := s.languageModel(ctx, j.account, j.modelAlias, j.effort)
	if errors.Is(err, relay.ErrModel) || language == nil && err == nil {
		j.modelAlias, j.effort = "", ""
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j.modelAlias = language.Model()
	return language, nil
}

func (out *ContextInspection) setPromptPreviews(p requestPrompt, window prompt.Window, definitions []model.ToolInfo) error {
	out.addPrompt(prompt.Fragment{Kind: "base", Source: "prompt", Role: model.MessageRoleDeveloper, Text: p.base})
	for _, fragment := range window.Snapshot {
		out.addPrompt(fragment)
	}
	for _, fragment := range p.live {
		out.addPrompt(fragment)
	}

	for _, info := range definitions {
		input := info.InputSchema
		if input == nil {
			input = map[string]any{"type": "object", "properties": info.Parameters, "required": info.Required}
		}
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		// Normalize our copy just as core does before dispatch.
		var normalized map[string]any
		if err := json.Unmarshal(raw, &normalized); err != nil {
			return err
		}
		schema.Normalize(normalized)
		raw, err = json.Marshal(normalized)
		if err != nil {
			return err
		}
		detail := ContextTool{Name: info.Name}
		var clipped bool
		detail.Description, clipped = clipActivity(info.Description, contextDetailLimit)
		detail.InputSchema, detail.Truncated = clipActivity(string(raw), contextDetailLimit)
		detail.Truncated = detail.Truncated || clipped
		out.Truncated = out.Truncated || detail.Truncated
		out.Tools = append(out.Tools, detail)
	}
	slices.SortFunc(out.Tools, func(a, b ContextTool) int { return cmp.Compare(a.Name, b.Name) })
	return nil
}

func (out *ContextInspection) setUsageEstimates(request []model.Message, definitions []model.ToolInfo, language model.LanguageModel) error {
	budget := modelCompactor(language)
	if limits, ok := language.(interface {
		ModelLimits() (int64, int64, []string)
	}); ok {
		out.ContextWindow, out.OutputLimit, _ = limits.ModelLimits()
	}
	out.CompactionThresholdBytes = int64(budget.BudgetBytes)
	out.CompactionThresholdTokens = budget.TriggerTokens
	if budget.BudgetTokens > 0 && (budget.TriggerTokens <= 0 || budget.TriggerTokens > budget.BudgetTokens) {
		out.CompactionThresholdTokens = budget.BudgetTokens
	}
	if budget.Project != nil {
		request = budget.Project(request)
	}
	tokens, err := prompt.MeasureBreakdown(request, definitions)
	if err != nil {
		return err
	}
	out.InputTokens, out.PromptTokens = tokens.InputTokens, tokens.PromptTokens
	out.HistoryTokens, out.ToolTokens = tokens.HistoryTokens, tokens.ToolTokens
	estimate, err := prompt.Measure("", request, definitions)
	if err != nil {
		return err
	}
	out.WillCompact = out.CompactionThresholdBytes > 0 && int64(estimate.Bytes) > out.CompactionThresholdBytes ||
		out.CompactionThresholdTokens > 0 && out.InputTokens >= out.CompactionThresholdTokens

	return nil
}

func (out *ContextInspection) addPrompt(fragment prompt.Fragment) {
	if fragment.Text == "" {
		return
	}
	out.PromptSections = append(out.PromptSections, ContextPromptSection{
		Kind: fragment.Kind, Source: fragment.Source, Scope: fragment.Scope, Role: string(fragment.Role),
		Text: strings.ToValidUTF8(fragment.Text, "�"), Characters: int64(utf8.RuneCountInString(fragment.Text)),
	})
}

func (out *ContextInspection) setMessagePage(history []model.Message, before *int64) error {
	out.MessageCount = int64(len(history))
	end := len(history)
	if before != nil {
		if *before > int64(end) {
			return ErrInvalid
		}
		end = int(*before - 1)
	}
	start := max(0, end-contextPageSize)
	if start > 0 {
		cursor := int64(start + 1)
		out.Before = &cursor
	}
	names := make(map[string]string)
	for i, message := range history[:end] {
		handoff := isInspectionHandoff(message)
		out.HasHandoff = out.HasHandoff || handoff
		entry := ContextMessage{Index: int64(i + 1), Role: string(message.Role)}
		if message.Metadata != nil {
			entry.Kind = message.Metadata.Kind
		} else if handoff {
			entry.Kind = "handoff"
		}
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok {
				names[call.ToolCallID] = call.ToolName
			}
			if i < start {
				continue
			}
			if len(entry.Parts) >= contextPartLimit {
				entry.Truncated = true
				continue
			}
			view, ok := inspectContextPart(part, names)
			if !ok {
				continue
			}
			entry.Parts = append(entry.Parts, view)
		}
		if i >= start {
			entry.clip()
			out.Truncated = out.Truncated || entry.Truncated
			out.Messages = append(out.Messages, entry)
		}
	}
	return nil
}

func (message *ContextMessage) clip() {
	remaining := contextDetailLimit
	for i := range message.Parts {
		part := &message.Parts[i]
		part.clip(&remaining, 512, &part.ToolName, &part.CallID, &part.MediaType, &part.Filename)
		message.Truncated = message.Truncated || part.Truncated
	}
	for _, kind := range []string{"text", "tool_call", "tool_result", "reasoning"} {
		for i := range message.Parts {
			part := &message.Parts[i]
			if part.Kind == kind {
				part.clip(&remaining, contextDetailLimit, &part.Text)
				message.Truncated = message.Truncated || part.Truncated
			}
		}
	}
}

func (part *ContextPart) clip(remaining *int, limit int, fields ...*string) {
	for _, field := range fields {
		var truncated bool
		*field, truncated = clipActivity(*field, min(limit, *remaining))
		*remaining -= len(*field)
		part.Truncated = part.Truncated || truncated
	}
}

func isInspectionHandoff(message model.Message) bool {
	if message.Metadata != nil {
		return message.Metadata.Kind == "handoff"
	}
	return message.Role == model.MessageRoleUser && slices.ContainsFunc(message.Content, func(part model.MessagePart) bool {
		text, ok := model.AsMessagePart[model.TextPart](part)
		return ok && strings.HasPrefix(text.Text, "Prior conversation handoff:\n")
	})
}

func inspectContextPart(raw model.MessagePart, names map[string]string) (ContextPart, bool) {
	switch part := raw.(type) {
	case model.TextPart:
		return ContextPart{Kind: "text", Text: part.Text}, true
	case model.ReasoningPart:
		return ContextPart{Kind: "reasoning", Text: part.Text}, part.Text != ""
	case model.FilePart:
		return ContextPart{Kind: "file", Filename: part.Filename, MediaType: part.MediaType}, true
	case model.ToolCallPart:
		return ContextPart{Kind: "tool_call", Text: part.Input, ToolName: part.ToolName, CallID: part.ToolCallID}, true
	case model.ToolResultPart:
		value := ContextPart{Kind: "tool_result", ToolName: names[part.ToolCallID], CallID: part.ToolCallID, Status: "completed"}
		switch part.Output.(type) {
		case model.ToolResultOutputContentText, *model.ToolResultOutputContentText:
			text, _ := model.AsToolResultOutputType[model.ToolResultOutputContentText](part.Output)
			value.Text = text.Text
			value.Status = toolTextStatus(value.ToolName, value.Text)
		case model.ToolResultOutputContentError, *model.ToolResultOutputContentError:
			detail, _ := model.AsToolResultOutputType[model.ToolResultOutputContentError](part.Output)
			value.Status = "failed"
			if detail.Error != nil {
				value.Text = detail.Error.Error()
			}
		case model.ToolResultOutputContentMedia, *model.ToolResultOutputContentMedia:
			detail, _ := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](part.Output)
			value.Text, value.MediaType = detail.Text, detail.MediaType
		default:
			value.Status = "unknown"
		}
		return value, true
	default:
		// Durable History is decoded into value parts. Future part types can be
		// skipped without serializing provider metadata or embedded media.
		return ContextPart{}, false
	}
}
