package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/run"
	"clara/internal/agent/prompts"
	"clara/pkg/model"
	"clara/pkg/tool"
)

var manageConversationsDescription = prompts.MustRender("tool-manage_conversations", nil)

type manageInput struct {
	Sources            []tool.DecisionSource `json:"sources,omitempty" description:"send: selected messages in this personal conversation, in order."`
	Acceptance         []string              `json:"acceptance,omitempty" description:"send: ordered deliverable criteria that require a parent review."`
	Supersedes         string                `json:"supersedes,omitempty" description:"send: dispatch_id being corrected in this same target."`
	Rework             string                `json:"rework,omitempty" description:"Requires supersedes. Use its needs_work report_id for one repair."`
	ReportID           string                `json:"report_id,omitempty" description:"report: immutable callback version."`
	Review             *tool.TaskReview      `json:"review,omitempty" description:"review: verdict and evidence for every criterion in order."`
	Action             string                `json:"action" description:"list, create, inspect, send, reviews, report, review, stop, rename, pin, archive, restore, delete, configure, plan_mode, answer, approve_plan, revise_plan, discard_plan, resume_plan, queue, change_queue, list_projects, create_project, update_project, delete_project, get_project_instructions, set_project_instructions, move, or reorder_sidebar"`
	ID                 string                `json:"id,omitempty"`
	Title              string                `json:"title,omitempty"`
	Text               string                `json:"text,omitempty"`
	Archived           *bool                 `json:"archived,omitempty" description:"list filter; omit to include archived conversations"`
	Before             int64                 `json:"before,omitempty" description:"inspect messages before this sequence; zero for latest page"`
	Mode               string                `json:"mode,omitempty" enum:"queue,steer" description:"send mode: queue (default) or steer"`
	ReplyTo            string                `json:"reply_to,omitempty"`
	Attachments        []string              `json:"attachments,omitempty" description:"Local workspace file paths."`
	Pinned             *bool                 `json:"pinned,omitempty"`
	ModelAlias         *string               `json:"model_alias,omitempty"`
	RuntimeMode        *string               `json:"runtime_mode,omitempty" enum:"standard,swarm,persistent" description:"Standard uses reasoning_effort. Swarm maximizes main agent effort and chooses child effort per task. Persistent adds independent review and continued execution."`
	Effort             *string               `json:"reasoning_effort,omitempty"`
	Enabled            *bool                 `json:"enabled,omitempty"`
	TurnID             string                `json:"turn_id,omitempty"`
	MessageID          string                `json:"message_id,omitempty" description:"Plan message ID for plan decisions, or queued message ID for change_queue"`
	QuestionSequence   int64                 `json:"question_sequence,omitempty"`
	Answers            map[string]string     `json:"answers,omitempty"`
	SkippedQuestionIDs []string              `json:"skipped_question_ids,omitempty"`
	QueueAction        string                `json:"queue_action,omitempty" description:"change_queue: resume, steer, remove; send: keep or clear paused queue"`
	QueueVersion       int64                 `json:"queue_version,omitempty" description:"Current version from queue or a queued send receipt."`
	ProjectID          *string               `json:"project_id,omitempty" description:"For list, omit for all projects or use an empty string for unassigned chats. For move, an empty string removes the chat from its project."`
	Project            *manageProject        `json:"project,omitempty" description:"Project settings."`
	Instructions       *string               `json:"instructions,omitempty" description:"Full AGENTS.md text. An empty string clears it."`
	Revision           string                `json:"revision,omitempty" description:"Current revision returned by clara__instructions__read."`
	SidebarVersion     *int64                `json:"sidebar_version,omitempty" description:"Current version from clara__project__list. Required for reordering."`
	ProjectIDs         []string              `json:"project_ids,omitempty" description:"Project IDs in the desired order."`
	ConversationIDs    []string              `json:"conversation_ids,omitempty" description:"Conversation IDs in the desired order for move or reorder_sidebar."`
	Sort               string                `json:"sort,omitempty" enum:"manual,updated" description:"For list and reorder_sidebar, manual or updated."`
}

func (in manageInput) validationError() string {
	switch in.Action {
	case "rename", "pin", "restore", "delete", "plan_mode", "approve_plan", "revise_plan", "resume_plan", "discard_plan", "change_queue", "queue", "stop", "send", "answer", "move", "archive", "inspect", "configure":
		if in.ID == "" {
			return in.Action + " requires an ordinary conversation id."
		}
	}
	switch in.Action {
	case "send":
		if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
			return "Provide nonempty text or at least one attachment."
		}
		if in.QueueAction != "" && in.Mode != "steer" {
			return "queue_action requires mode=steer."
		}
	case "approve_plan", "revise_plan", "resume_plan", "discard_plan":
		if in.MessageID == "" {
			return in.Action + " requires the plan message_id."
		}
		if in.Action == "revise_plan" && strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
			return "revise_plan requires text or attachments describing the changes."
		}
	case "change_queue":
		if !slices.Contains([]string{"resume", "steer", "remove"}, in.QueueAction) {
			return "change_queue requires queue_action resume, steer or remove."
		}
		if in.QueueAction != "resume" && in.MessageID == "" {
			return "Use the queued message_id for steer or remove."
		}
	}
	if in.Rework != "" && in.Supersedes == "" {
		return "rework requires supersedes (the original dispatch_id)."
	}
	return ""
}

type managementRunner struct {
	tool.Tool
	run func(context.Context, manageInput, model.ToolCall) (tool.Result, error)
}

func (s *Service) manageTool(j job) managementRunner {
	run := func(ctx context.Context, in manageInput, call model.ToolCall) (tool.Result, error) {
		if message := in.validationError(); message != "" {
			return tool.ErrorResult(message), nil
		}
		if err := s.resolveManagedReference(ctx, j.account, &in); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		result, err := s.manage(ctx, j, call.ID, in)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		response, err := resultJSON(s.projectManagedReferences(ctx, j.account, in.ID, result))
		if text, ok := result.(string); ok {
			response.ScriptValue = text
		}
		return response, err
	}
	def := tool.Definition{Name: "manage_conversations", OutputSchema: administrationSchema, Description: manageConversationsDescription, Effects: []tool.Effect{tool.EffectState}}
	return managementRunner{Tool: tool.FuncWithCall(def, run), run: run}
}

func (s *Service) managedMessageQuery(account, owner string) *ent.MessageQuery {
	return s.DB.Message.Query().Where(message.ConversationIDEQ(owner),
		message.HasConversationWith(conv.AccountIDEQ(account), conv.KindEQ(conv.KindOrdinary), conv.TemporaryEQ(false)))
}

func (s *Service) resolveManagedReference(ctx context.Context, account string, input *manageInput) error {
	query := s.managedMessageQuery(account, input.ID)
	switch input.Action {
	case "send":
		return resolveModelMessageKey(ctx, query, &input.ReplyTo)
	case "approve_plan", "revise_plan", "discard_plan", "resume_plan", "change_queue":
		return resolveModelMessageKey(ctx, query, &input.MessageID)
	default:
		return nil
	}
}

func (s *Service) projectManagedReferences(ctx context.Context, account, owner string, result any) any {
	var keys []string
	switch view := result.(type) {
	case managedConversation:
		keys = append(keys, view.PlanMessageID)
		if view.Plan != nil {
			keys = append(keys, view.Plan.MessageID)
		}
		for _, item := range view.Messages {
			keys = append(keys, item.ID, item.ReplyTo, item.SendKey)
		}
		for _, item := range view.Queue.Messages {
			keys = append(keys, item.ID, item.ReplyTo)
		}
	case Queue:
		for _, item := range view.Messages {
			keys = append(keys, item.ID, item.ReplyTo)
		}
	case DispatchReceipt:
		receipt, err := modelDispatchReceipt(ctx, s.managedMessageQuery(account, owner), view)
		if err != nil {
			// Formatting a receipt must not turn an already committed dispatch into an error.
			return result
		}
		return receipt
	default:
		return result
	}
	refs, err := loadModelMessageReferences(ctx, s.managedMessageQuery(account, owner), keys)
	if err != nil {
		return result
	}
	projectQueue := func(queue *Queue) {
		for index := range queue.Messages {
			item := &queue.Messages[index]
			item.ID, item.ReplyTo = refs.reference(item.ID), refs.reference(item.ReplyTo)
		}
	}
	switch view := result.(type) {
	case managedConversation:
		view.PlanMessageID = refs.reference(view.PlanMessageID)
		view.PendingPlan = view.PendingPlan.forModel(refs)
		view.Plan = view.Plan.forModel(refs)
		for index := range view.Messages {
			item := &view.Messages[index]
			item.ID, item.ReplyTo, item.SendKey = refs.reference(item.ID), refs.reference(item.ReplyTo), refs.reference(item.SendKey)
			item.ChannelID = modelChannelReference(item.ChannelID)
		}
		projectQueue(&view.Queue)
		return view
	case Queue:
		projectQueue(&view)
		return view
	default:
		return result
	}
}

func (s *Service) manage(ctx context.Context, j job, call string, in manageInput) (any, error) {
	if err := RequirePersonalAgent(ctx, s.DB.Client, j.account); err != nil {
		return nil, err
	}
	if _, err := s.DB.Client.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), run.KindEQ(run.KindClara),
		run.StateEQ(run.StateRunning), run.HasConversationWith(conv.AccountIDEQ(j.account), conv.HasResidentAgents())).OnlyID(ctx); err != nil {
		return nil, err
	}
	switch in.Action {
	case "list":
		query := s.DB.Conversation.Query().Where(conv.AccountIDEQ(j.account), conv.KindEQ(conv.KindOrdinary), conv.TemporaryEQ(false))
		if in.Archived != nil {
			query.Where(conv.ArchivedEQ(*in.Archived))
		}
		if in.ProjectID != nil {
			query.Where(conv.GroupIDEQ(*in.ProjectID))
		}
		switch in.Sort {
		case "":
			query.Order(ent.Desc(conv.FieldPinned, conv.FieldUpdatedAt))
		case "manual":
			query.Order(ent.Asc(conv.FieldManualOrder))
		case "updated":
			query.Order(ent.Desc(conv.FieldUpdatedAt))
		default:
			return nil, ErrInvalid
		}
		return query.Order(ent.Asc(conv.FieldID)).All(ctx)
	case "create":
		var selection ModelSelection
		if in.ModelAlias != nil {
			selection.Alias = *in.ModelAlias
		}
		if in.RuntimeMode != nil && *in.RuntimeMode != "standard" {
			selection.RuntimeMode = *in.RuntimeMode
		}
		if in.Effort != nil {
			selection.Effort = *in.Effort
		}
		var project, request string
		if in.ProjectID != nil && *in.ProjectID != "" {
			project, request = *in.ProjectID, (dispatchSource{Run: j.turn, Call: call}).ID()
		}
		return s.createConversation(ctx, j.account, in.Title, "", false, project, request, false, selection, ConversationCreationOptions{})
	case "list_projects", "create_project", "update_project", "delete_project", "get_project_instructions", "set_project_instructions", "move", "reorder_sidebar":
		return s.manageProjectSidebar(ctx, j, call, in)
	case "reviews":
		return s.pendingReviews(ctx, j.conversation)
	case "report":
		return s.readReport(ctx, j, in.ReportID)
	case "review":
		return s.reviewReport(ctx, j, call, in.Review)
	case "send", "approve_plan", "revise_plan":
		return s.dispatchMessage(ctx, j, call, in)
	}
	c, err := s.Get(ctx, j.account, in.ID)
	if err != nil {
		return nil, err
	}
	if c.Kind != "ordinary" {
		return nil, ErrNotOrdinary
	}
	if err := requireSharedMemory(ctx, s.DB.Client, j.account, c.ID); err != nil {
		return nil, err
	}
	if in.Action == "inspect" {
		return s.inspectConversation(ctx, c, in.Before)
	}
	if c.Archived && in.Action != "restore" {
		return nil, ErrArchived
	}
	switch in.Action {
	case "stop":
		return "stopped", s.Stop(ctx, j.account, in.ID, true, in.TurnID)
	case "rename":
		return s.Update(ctx, j.account, in.ID, &in.Title, nil, nil, true)
	case "pin":
		if in.Pinned == nil {
			return nil, fmt.Errorf("%w: pin requires pinned (true or false)", ErrInvalid)
		}
		return s.SetPresentation(ctx, j.account, in.ID, Presentation{Pinned: in.Pinned})
	case "configure":
		if in.RuntimeMode != nil && *in.RuntimeMode == "standard" {
			in.RuntimeMode = new("")
		}
		if in.ModelAlias == nil && in.Effort == nil && in.RuntimeMode == nil {
			return nil, fmt.Errorf("%w: provide model_alias, reasoning_effort or runtime_mode", ErrInvalid)
		}
		return s.SetPresentation(ctx, j.account, in.ID, Presentation{ModelAlias: in.ModelAlias, Effort: in.Effort, RuntimeMode: in.RuntimeMode})
	case "plan_mode":
		if in.Enabled == nil {
			return nil, fmt.Errorf("%w: plan_mode requires enabled (true or false)", ErrInvalid)
		}
		return "updated", s.SetPlanMode(ctx, j.account, in.ID, *in.Enabled)
	case "archive", "restore":
		archive := in.Action == "archive"
		return s.Update(ctx, j.account, in.ID, nil, &archive, nil, true)
	case "delete":
		return "deleted", s.Delete(ctx, j.account, in.ID, true)
	case "answer":
		return "answered", s.Answer(ctx, j.account, in.ID, in.TurnID, in.QuestionSequence, in.Answers, QuestionAnswerOptions{syncOnly: true, SkippedIDs: in.SkippedQuestionIDs})
	case "discard_plan", "resume_plan":
		plan, _, err := s.ControlPlan(ctx, j.account, in.ID, in.MessageID, strings.TrimSuffix(in.Action, "_plan"))
		if err != nil {
			return nil, err
		}
		return plan.State, nil
	case "queue":
		return s.MessageQueue(ctx, j.account, in.ID)
	case "change_queue":
		if in.QueueAction != "resume" && in.QueueAction != "steer" && in.QueueAction != "remove" {
			return nil, ErrInvalid
		}
		return s.ChangeQueue(ctx, j.account, in.ID, in.MessageID, in.QueueAction, in.QueueVersion, (dispatchSource{Run: j.turn, Call: call}).ID())
	default:
		return nil, fmt.Errorf("%w: unknown conversation management action %q", ErrInvalid, in.Action)
	}
}

type managedQuestion struct {
	TurnID       string          `json:"turn_id"`
	Sequence     int64           `json:"sequence"`
	Asynchronous bool            `json:"asynchronous"`
	CanAnswer    bool            `json:"can_answer"`
	Questions    json.RawMessage `json:"questions"`
}

type managedPlan struct {
	MessageID   string   `json:"message_id"`
	State       string   `json:"state"`
	TurnID      string   `json:"turn_id,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	BlocksQueue bool     `json:"blocks_queue,omitempty"`
	Actions     []string `json:"actions,omitempty"`
}

func (p *managedPlan) forModel(refs modelMessageReferences) *managedPlan {
	if p == nil {
		return nil
	}
	result := *p
	result.MessageID = refs.reference(p.MessageID)
	return &result
}

func planActionsEnabled(ctx context.Context, client *ent.Client, chat *ent.Conversation) (bool, error) {
	if chat.Archived || chat.Locked || chat.Paused {
		return false, nil
	}
	busy, err := client.Conversation.Query().Where(conv.IDEQ(chat.ID), conv.Or(conversationBusy(), conv.HasRunsWith(unconfirmedRun()))).Exist(ctx)
	return !busy, err
}

func describeManagedPlan(row *ent.ConversationPlan, planMode, actionable bool) *managedPlan {
	if row == nil {
		return nil
	}
	plan := &managedPlan{MessageID: row.ID, State: row.State, TurnID: row.TurnID, Summary: row.Summary, BlocksQueue: row.State == planPending}
	if actionable {
		switch row.State {
		case planPending:
			if planMode {
				plan.Actions = []string{"approve_plan", "revise_plan"}
			}
			plan.Actions = append(plan.Actions, "discard_plan")
		case planPaused, planBlocked:
			plan.Actions = []string{"resume_plan", "discard_plan"}
		}
	}
	return plan
}

type managedMessage struct {
	Sequence, CreatedAt, Feedback, FeedbackRevision int64
	ID, ConversationID, TurnID, Role, Body, ReplyTo string
	SendKey, ChannelID, ChannelLabel                string
	Attachment                                      *MessageAttachment
	DeliveryState, SourceAgentID, SourceName        string
	Callback, QuestionQuote                         string
	QuestionReplies                                 tool.QuestionReplies `json:",omitempty"`
	PlanProposal                                    bool
}

type managedConversation struct {
	Conversation         *ent.Conversation `json:"conversation"`
	State                string            `json:"state"`
	TurnID               string            `json:"turn_id,omitempty"`
	Error                string            `json:"error,omitempty"`
	RequiresConfirmation bool              `json:"requires_confirmation"`
	PendingQuestions     []managedQuestion `json:"pending_questions,omitempty"`
	Question             *managedQuestion  `json:"question,omitempty"`
	PendingPlan          *managedPlan      `json:"pending_plan,omitempty"`
	Plan                 *managedPlan      `json:"plan,omitempty"`
	PlanMessageID        string            `json:"plan_message_id,omitempty"`
	Messages             []managedMessage  `json:"messages"`
	HasOlder             bool              `json:"has_older"`
	Before               int64             `json:"next_before,omitempty"`
	Queue                Queue             `json:"queue"`
}

func latestOrdinaryRun(ctx context.Context, client *ent.Client, conversation string) (*ent.Run, error) {
	return client.Run.Query().Where(run.ConversationIDEQ(conversation), run.KindEQ(run.KindOrdinary)).
		Order(ent.Desc(run.FieldStartedAt, run.FieldSequence)).First(ctx)
}

func (s *Service) inspectConversation(ctx context.Context, c *ent.Conversation, before int64) (managedConversation, error) {
	result := managedConversation{Conversation: c, State: "idle", Messages: []managedMessage{}}
	if before < 0 {
		return result, ErrInvalid
	}
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		if err := requireSharedMemory(ctx, client, c.AccountID, c.ID); err != nil {
			return err
		}
		current, err := ownedConversation(ctx, client, c.AccountID, c.ID)
		if err != nil {
			return err
		}
		result.Conversation = current
		page := tx.Message.Query().Where(message.ConversationIDEQ(c.ID))
		if before > 0 {
			page.Where(message.IDLT(before))
		}
		messages, err := page.Order(ent.Desc(message.FieldID)).Limit(30).All(ctx)
		if err != nil {
			return err
		}
		slices.Reverse(messages)
		for _, row := range messages {
			file, err := MessageFile(row)
			if err != nil {
				return err
			}
			result.Messages = append(result.Messages, managedMessage{
				Sequence: row.ID, ID: row.Key, ConversationID: row.ConversationID, TurnID: row.TurnID,
				Role: row.Role, Body: row.Body, ReplyTo: row.ReplyTo, Attachment: file, SendKey: row.SendKey, CreatedAt: row.CreatedAt,
				PlanProposal: row.PlanProposal, ChannelID: row.ChannelID, ChannelLabel: row.ChannelLabel,
				DeliveryState: row.DeliveryState, SourceAgentID: row.SourceAgentID, SourceName: row.SourceName,
				Callback: row.Callback, QuestionQuote: row.QuestionQuote, QuestionReplies: row.QuestionReplies,
				Feedback: row.Feedback, FeedbackRevision: row.FeedbackRevision,
			})
		}
		if len(messages) > 0 {
			result.Before = messages[0].ID
			result.HasOlder, err = tx.Message.Query().Where(message.ConversationIDEQ(c.ID), message.IDLT(result.Before)).Exist(ctx)
			if err != nil {
				return err
			}
		}
		latest, err := latestOrdinaryRun(ctx, client, c.ID)
		if err == nil {
			result.TurnID, result.State, result.Error = latest.ID, string(latest.State), latest.Error
			result.RequiresConfirmation = latest.State == run.StateInterrupted && !latest.Acknowledged
		} else if !ent.IsNotFound(err) {
			return err
		}
		pending, err := tx.QuestionWait.Query().Where(questionwait.ConversationIDEQ(c.ID), questionwait.ResolvedAtEQ(0)).
			WithEvent().Order(ent.Asc(questionwait.FieldEventSequence)).All(ctx)
		if err != nil {
			return err
		}
		for _, wait := range pending {
			async := wait.Asynchronous || wait.DeadlineMs > 0
			card := managedQuestion{
				TurnID: wait.TurnID, Sequence: wait.EventSequence, Asynchronous: async,
				CanAnswer: !async && !current.Archived && !current.Locked, Questions: json.RawMessage(wait.Edges.Event.Body),
			}
			result.PendingQuestions = append(result.PendingQuestions, card)
			if !async && result.Question == nil {
				result.Question = &card
			}
		}
		approved, pendingPlan, err := ReadConversationPlans(ctx, client, current)
		if err != nil {
			return err
		}
		var actionable bool
		if pendingPlan != nil || approved != nil && (approved.State == planPaused || approved.State == planBlocked) {
			actionable, err = planActionsEnabled(ctx, client, current)
			if err != nil {
				return err
			}
		}
		result.Plan = describeManagedPlan(approved, current.PlanMode, actionable && pendingPlan == nil)
		result.PendingPlan = describeManagedPlan(pendingPlan, current.PlanMode, actionable)
		if pendingPlan != nil {
			result.PlanMessageID = pendingPlan.ID
		}
		result.Queue, err = ReadQueue(ctx, tx, c.ID)
		return err
	})
	return result, err
}
