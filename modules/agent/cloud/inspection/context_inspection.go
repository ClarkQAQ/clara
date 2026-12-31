package inspection

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	contexttools "clara/internal/selected/agent/agent/context"
	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud/toolset"
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/composer"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/models/cloud"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

const (
	contextPageSize    = 50
	ContextDetailLimit = 16 << 10
	contextPartLimit   = 128
)

var ErrContextChanged = host.ErrContextChanged

type ContextInspection struct {
	Version, InspectedAt, MessageCount                   int64
	Before                                               *int64
	ModelAlias, ReasoningEffort, RuntimeMode, Mode       string
	ContextWindow, OutputLimit                           int64
	CompactionThresholdTokens, CompactionThresholdBytes  int64
	InputTokens, PromptTokens, ToolTokens, HistoryTokens int64
	Active, WillCompact, HasHandoff, Truncated           bool
	PromptSections                                       []ContextPromptSection
	Injections                                           []ContextPromptSection
	LastPrefix                                           *prompt.PrefixSummary
	Messages                                             []ContextMessage
	Tools                                                []ContextTool
	Usage                                                *usage.ContextUsage
	running                                              bool
}

type ContextPromptSection struct {
	prompt.Preview
	Characters int64
	Truncated  bool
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

func (s *Service) Context(ctx context.Context, account, conversation string, choice *composer.ModelSelection, before, version *int64) (ContextInspection, error) {
	return s.inspectContext(ctx, account, conversation, choice, before, version, false)
}

func (s *Service) Summary(ctx context.Context, account, conversation string, choice *composer.ModelSelection) (ContextInspection, error) {
	return s.inspectContext(ctx, account, conversation, choice, nil, nil, true)
}

func (s *Service) inspectContext(ctx context.Context, account, conversation string, choice *composer.ModelSelection, before, version *int64, summaryOnly bool) (ContextInspection, error) {
	var inspection ContextInspection
	if conversation == "" || (before == nil) != (version == nil) || before != nil && *before < 2 {
		return inspection, host.ErrInvalid
	}
	j, state, err := s.ReadContextInspection(ctx, account, conversation, before, version, &inspection)
	if err != nil {
		return ContextInspection{}, err
	}
	refs, err := s.History.ModelMessageReferences(ctx, j, state.History)
	if err != nil {
		return ContextInspection{}, err
	}
	if summaryOnly {
		inspection.MessageCount = int64(len(state.History))
	} else if before != nil {
		if err := inspection.setMessagePage(refs.Project(state.History), before); err != nil {
			return ContextInspection{}, err
		}
	}
	if before != nil {
		return inspection, nil
	}

	explicitChoice := choice != nil && !inspection.Active
	if explicitChoice {
		if !host.ValidRuntime(choice.RuntimeMode, j.Kind == "clara") {
			return ContextInspection{}, host.ErrInvalid
		}
		j.ModelAlias, j.Effort, j.RuntimeMode = choice.Alias, choice.Effort, choice.RuntimeMode
	}
	language, err := s.inspectionModel(ctx, &j, explicitChoice)
	if err != nil {
		return ContextInspection{}, err
	}
	inspection.ModelAlias, inspection.RuntimeMode = j.ModelAlias, j.RuntimeMode
	inspection.ReasoningEffort = core.RuntimeEffort(language, j.RuntimeMode, j.Effort)
	role := roles.CodingRole
	inspection.Mode = string(prompt.Execute)
	if j.Kind == "clara" {
		role = roles.ResidentRole
	} else if j.InPlanMode() {
		inspection.Mode = string(prompt.Plan)
	}
	tools, cwd, err := s.Tools.PrepareTools(ctx, &j)
	if err != nil {
		return ContextInspection{}, err
	}
	views := viewtools.New(s.Workspace.RunWorkspaceFiles(j, cwd), s.ImageReferenceSecrets, j.Conversation, "", imagelimits.ForModel(language))
	manager, err := s.Terminals.ForConversation(ctx, j, cwd)
	if err != nil {
		return ContextInspection{}, err
	}
	tools = append(tools, manager.Tools()...)
	tools = views.AppendTool(tools)
	tools = toolset.AppendRun(j, tools, language, &contexttools.Editor{}, nil)
	runtime := s.Runtime.TurnRuntime(ctx, j, state, nil)
	if runtime.Mode == core.Persistent && !runtime.Planning {
		tools = append(tools, runtime.Sleep())
	}
	access, err := s.References.ActiveKnowledgeAccess(ctx, j)
	if err != nil {
		return ContextInspection{}, err
	}
	window, _ := prompt.LoadWindow(state.PromptWindow)
	var previous []prompt.Fragment
	if inspection.running {
		previous = window.Snapshot
		if n := len(state.PendingContext); n > 0 {
			previous = state.PendingContext[n-1].Fragments
		}
	}
	p, err := s.Prompting.Prompt(ctx, j, role, cwd(), tools, nil, previous)
	if err != nil {
		return ContextInspection{}, err
	}
	if err := s.Prompting.AppendKnowledgePrompt(ctx, j, &p, access); err != nil {
		return ContextInspection{}, err
	}
	p.Fragments = runtime.WithClock(p.Fragments)
	p.Inputs, p.Memory = state.PendingContext, state.PendingMemory
	p.PrivateImage = state.PrivateImage
	if inspection.running {
		// The task scope lives in the running worker. Keep its last projection
		// until the worker checkpoints a change or the run ends.
		for _, f := range window.Snapshot {
			if f.Kind == "tasks" && f.Role == model.MessageRoleUser {
				p.Fragments = append(p.Fragments, f)
			}
		}
	} else {
		change, err := s.Prompting.ReadMemoryChange(ctx, j, state)
		if err != nil {
			return ContextInspection{}, err
		}
		if change != nil {
			p.Memory = append(p.Memory, *change)
		}
	}
	p.Base = prompting.AgentBase(language, p.Base)
	request, next, err := p.PrepareWindow(state.History, window)
	if err != nil {
		return ContextInspection{}, err
	}
	definitions := p.Scope.PromptDefinitions(p.Tools)
	if !summaryOnly {
		inspection.LastPrefix = window.LastPrefix()
		if err := inspection.setMessagePage(refs.Project(state.History), nil); err != nil {
			return ContextInspection{}, err
		}
		if err := inspection.setPromptPreviews(p.Base, next, definitions); err != nil {
			return ContextInspection{}, err
		}
	}
	if err := inspection.SetUsageEstimates(p.Project(request, refs), definitions, language, prompting.ModelCompactor(language, s.Settings), next); err != nil {
		return ContextInspection{}, err
	}
	return inspection, nil
}

func (s *Service) ReadContextInspection(ctx context.Context, account, conversation string, before, version *int64, inspection *ContextInspection) (turnstate.Job, *checkpoint.State, error) {
	var j turnstate.Job
	var working *ent.AgentContext
	var runningCheckpoint []byte
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		selected, err := runevents.OwnedConversation(ctx, client, account, conversation)
		if err != nil {
			return err
		}
		working, err = chatlog.WorkingContext(ctx, client, conversation)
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
		inspection.InspectedAt = host.Now()
		j = turnstate.Job{
			Identity:                 turnstate.Identity{Conversation: conversation, Account: account, Kind: string(selected.Kind)},
			Title:                    selected.Title,
			Cwd:                      selected.Cwd,
			ModelAlias:               selected.ModelAlias,
			Effort:                   selected.ReasoningEffort,
			RuntimeMode:              selected.RuntimeMode,
			Plan:                     selected.PlanMode,
			Temporary:                selected.Temporary,
			TemporaryPersonalization: selected.TemporaryPersonalization,
		}
		j.Project, err = turnstate.ReadProject(ctx, client, account, selected.GroupID)
		if err != nil {
			return err
		}
		active, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation), runevents.ActiveRunState(), run.BackgroundTickEQ(false)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if active != nil {
			inspection.Active = true
			j.Turn, j.ModelAlias, j.Effort = active.ID, active.ModelAlias, active.ReasoningEffort
			j.RuntimeMode = active.RuntimeMode
			j.PlanID = active.PlanID
			if active.PlanMode != nil {
				j.Plan = *active.PlanMode
			}
			if active.State == run.StateRunning || active.State == run.StateStopping {
				inspection.running = true
				runningCheckpoint = active.Checkpoint
			}
		}
		inspection.Usage, err = usage.ReadLatestContextUsage(ctx, client, conversation)
		return err
	})
	if err != nil {
		return j, nil, err
	}
	state := &checkpoint.State{PromptWindow: working.PromptWindow}
	if len(runningCheckpoint) > 0 {
		var pending struct {
			PendingContext           []prompt.InputSnapshot
			PendingMemory            []checkpoint.MemoryChange
			PrivateImage             bool `json:"Knowledge,omitempty"`
			Temporary                bool
			TemporaryPersonalization *bool
		}
		if err := json.Unmarshal(runningCheckpoint, &pending); err != nil {
			return j, nil, err
		}
		state.PendingContext, state.PendingMemory = pending.PendingContext, pending.PendingMemory
		state.PrivateImage = pending.PrivateImage
		if pending.Temporary {
			j.Temporary, j.TemporaryPersonalization = true, pending.TemporaryPersonalization
		}
	}
	if err := json.Unmarshal(working.History, &state.History); err != nil {
		return j, nil, err
	}
	state.DiscardLegacyPrompt()
	return j, state, nil
}

func (s *Service) inspectionModel(ctx context.Context, j *turnstate.Job, explicit bool) (model.LanguageModel, error) {
	if s.SelectModel != nil {
		alias, err := s.SelectModel(ctx, nil, j.Account, j.ModelAlias, j.Effort)
		if errors.Is(err, relay.ErrModel) && !explicit && j.Effort != "" {
			alias, err = s.SelectModel(ctx, nil, j.Account, j.ModelAlias, "")
			if err == nil {
				j.Effort = ""
			}
		}
		if errors.Is(err, relay.ErrModel) {
			j.ModelAlias, j.Effort = "", ""
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		j.ModelAlias = alias
	}
	language, err := s.LanguageModel(ctx, j.Account, j.ModelAlias, j.Effort)
	if errors.Is(err, relay.ErrModel) || language == nil && err == nil {
		j.ModelAlias, j.Effort = "", ""
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j.ModelAlias = language.Model()
	return language, nil
}

func (out *ContextInspection) setPromptPreviews(base string, window prompt.Window, definitions []model.ToolInfo) error {
	active, injections := window.Inspect(base)
	out.PromptSections, out.Injections = contextPrompts(active), contextPrompts(injections)

	for _, info := range definitions {
		raw, err := json.Marshal(info.InputSchema)
		if err != nil {
			return err
		}
		detail := ContextTool{Name: info.Name}
		var clipped bool
		detail.Description, clipped = activity.ClipActivity(info.Description, ContextDetailLimit)
		detail.InputSchema, detail.Truncated = activity.ClipActivity(string(raw), ContextDetailLimit)
		detail.Truncated = detail.Truncated || clipped
		out.Truncated = out.Truncated || detail.Truncated
		out.Tools = append(out.Tools, detail)
	}
	return nil
}

func (out *ContextInspection) SetUsageEstimates(request []model.Message, definitions []model.ToolInfo, language model.LanguageModel, budget prompt.Compactor, window prompt.Window) error {
	out.ContextWindow, out.OutputLimit = budget.BudgetTokens, budget.MaxOutputTokens
	out.CompactionThresholdBytes = int64(budget.BudgetBytes)
	out.CompactionThresholdTokens = budget.BlockingThreshold()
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
	previous := window
	budget.ActiveContextTokens = previous.CalibratedTokens(window.Observe(request, definitions, prompting.PromptRoute(language)))
	out.WillCompact = budget.Reached(estimate)

	return nil
}

func contextPrompts(previews []prompt.Preview) []ContextPromptSection {
	sections := make([]ContextPromptSection, len(previews))
	for i, p := range previews {
		p.Text = strings.ToValidUTF8(p.Text, "�")
		sections[i] = ContextPromptSection{Preview: p, Characters: int64(utf8.RuneCountInString(p.Text))}
	}
	return sections
}

func (out *ContextInspection) setMessagePage(history []model.Message, before *int64) error {
	out.MessageCount = int64(len(history))
	end := len(history)
	if before != nil {
		if *before > int64(end) {
			return host.ErrInvalid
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
	remaining := ContextDetailLimit
	for i := range message.Parts {
		part := &message.Parts[i]
		part.clip(&remaining, 512, &part.ToolName, &part.CallID, &part.MediaType, &part.Filename)
		message.Truncated = message.Truncated || part.Truncated
	}
	for _, kind := range []string{"text", "tool_call", "tool_result", "reasoning"} {
		for i := range message.Parts {
			part := &message.Parts[i]
			if part.Kind == kind {
				part.clip(&remaining, ContextDetailLimit, &part.Text)
				message.Truncated = message.Truncated || part.Truncated
			}
		}
	}
}

func (part *ContextPart) clip(remaining *int, limit int, fields ...*string) {
	for _, field := range fields {
		var truncated bool
		*field, truncated = activity.ClipActivity(*field, min(limit, *remaining))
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
			value.Status = activity.ToolTextStatus(value.ToolName, value.Text)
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
