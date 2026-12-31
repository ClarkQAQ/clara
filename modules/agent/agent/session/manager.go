package session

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
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/composer"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/chat/cloud/workspace"
	"clara/internal/selected/storage/cloud/agentfs"
	questiontool "clara/pkg/tool/question"
)

func (s *Service) managedMessageQuery(account, owner string) *ent.MessageQuery {
	return s.DB.Message.Query().Where(message.ConversationIDEQ(owner),
		message.HasConversationWith(conv.AccountIDEQ(account), conv.TemporaryEQ(false)))
}

func (s *Service) resolveManagedReference(ctx context.Context, account string, input *Request) error {
	query := s.managedMessageQuery(account, input.ID)
	switch input.Action {
	case "send":
		return chatlog.ResolveModelMessageKey(ctx, query, &input.ReplyTo)
	case "approve_plan", "revise_plan", "discard_plan", "resume_plan", "change_queue":
		return chatlog.ResolveModelMessageKey(ctx, query, &input.MessageID)
	default:
		return nil
	}
}

func (s *Service) projectManagedReferences(ctx context.Context, account, owner string, result any) any {
	var keys []string
	switch view := result.(type) {
	case ManagedConversation:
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
	case chats.Queue:
		for _, item := range view.Messages {
			keys = append(keys, item.ID, item.ReplyTo)
		}
	case chats.DispatchReceipt:
		receipt, err := chats.ModelDispatchReceipt(ctx, s.managedMessageQuery(account, owner), view)
		if err != nil {
			// Formatting a receipt must not turn an already committed dispatch into an error.
			return result
		}
		return receipt
	default:
		return result
	}
	refs, err := chatlog.LoadModelMessageReferences(ctx, s.managedMessageQuery(account, owner), keys)
	if err != nil {
		return result
	}
	projectQueue := func(queue *chats.Queue) {
		for index := range queue.Messages {
			item := &queue.Messages[index]
			item.ID, item.ReplyTo = refs.Reference(item.ID), refs.Reference(item.ReplyTo)
		}
	}
	switch view := result.(type) {
	case ManagedConversation:
		view.PlanMessageID = refs.Reference(view.PlanMessageID)
		view.PendingPlan = view.PendingPlan.ForModel(refs)
		view.Plan = view.Plan.ForModel(refs)
		for index := range view.Messages {
			item := &view.Messages[index]
			item.ID, item.ReplyTo, item.SendKey = refs.Reference(item.ID), refs.Reference(item.ReplyTo), refs.Reference(item.SendKey)
			item.ChannelID = chatlog.ModelChannelReference(item.ChannelID)
		}
		projectQueue(&view.Queue)
		return view
	case chats.Queue:
		projectQueue(&view)
		return view
	default:
		return result
	}
}

func (s *Service) Manage(ctx context.Context, j turnstate.Job, call string, in Request) (any, error) {
	if err := workspace.AuthorizeManagement(ctx, s.DB.Client, j); err != nil {
		return nil, err
	}
	if in.Cwd != nil {
		target, err := agentfs.ResolveWorkspace(*in.Cwd, agentfs.DefaultCwd, "")
		if err != nil {
			return nil, err
		}
		in.Cwd = new(target.String())
	}
	switch in.Action {
	case "create":
		var selection composer.ModelSelection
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
			project, request = *in.ProjectID, (chats.DispatchSource{Run: j.Turn, Call: call}).ID()
		}
		chat, err := s.Conversations.CreateConversation(ctx, j.Account, in.Title, "", false, project, request, false, selection, chats.ConversationCreationOptions{})
		if err == nil && in.Cwd != nil {
			return s.Conversations.SetPresentation(ctx, j.Account, chat.ID, chats.Presentation{Cwd: in.Cwd})
		}
		return chat, err
	case "send", "approve_plan", "revise_plan":
		return s.DispatchMessage(ctx, j, call, in)
	}
	c, err := s.Conversations.Get(ctx, j.Account, in.ID)
	if err != nil {
		return nil, err
	}
	if err := workspace.RequireSharedMemory(ctx, s.DB.Client, j.Account, c.ID); err != nil {
		return nil, err
	}
	if in.Action == "recent_answers" {
		return s.recentSessionAnswers(ctx, c, in.Before)
	}
	if c.Kind != "ordinary" && in.Action != "inspect" && in.Action != "stop" && in.Action != "queue" && in.Action != "change_queue" {
		return nil, host.ErrNotOrdinary
	}
	if in.Action == "inspect" {
		view, err := s.InspectConversation(ctx, c, in.Before)
		if j.Kind == "ordinary" && err == nil {
			view = s.projectManagedReferences(ctx, j.Account, c.ID, view).(ManagedConversation)
			return map[string]any{"id": c.ID, "cwd": c.Cwd, "model_alias": c.ModelAlias, "reasoning_effort": c.ReasoningEffort, "state": view.State, "pending_questions": view.PendingQuestions, "pending_plan": view.PendingPlan, "plan": view.Plan}, nil
		}
		return view, err
	}
	if c.Archived && in.Action != "restore" {
		return nil, host.ErrArchived
	}
	switch in.Action {
	case "stop":
		return "stopped", s.Conversations.Stop(ctx, j.Account, in.ID, j.Kind != "ordinary", in.TurnID)
	case "configure":
		if in.RuntimeMode != nil && *in.RuntimeMode == "standard" {
			in.RuntimeMode = new("")
		}
		prefs := chats.Presentation{ModelAlias: in.ModelAlias, Effort: in.Effort, RuntimeMode: in.RuntimeMode, Pinned: in.Pinned, Cwd: in.Cwd}
		if in.Title != "" {
			prefs.Title = &in.Title
		}
		if j.Kind == "ordinary" && (prefs.Title != nil || in.Pinned != nil || in.Enabled != nil || in.RuntimeMode != nil) {
			return nil, host.ErrInvalid
		}
		out, err := s.Conversations.SetPresentation(ctx, j.Account, in.ID, prefs)
		if err == nil && in.Enabled != nil {
			if err = s.Conversations.SetPlanMode(ctx, j.Account, in.ID, *in.Enabled); err != nil {
				return nil, err
			}
			out.PlanMode = *in.Enabled
		}
		return out, err
	case "archive", "restore":
		archive := in.Action == "archive"
		return s.Conversations.Update(ctx, j.Account, in.ID, nil, &archive, nil, true)
	case "delete":
		return "deleted", s.Conversations.Delete(ctx, j.Account, in.ID, true)
	case "answer":
		return "answered", s.Conversations.Answer(ctx, j.Account, in.ID, in.TurnID, in.QuestionSequence, in.Answers, chats.QuestionAnswerOptions{SkippedIDs: in.SkippedQuestionIDs})
	case "discard_plan", "resume_plan":
		plan, _, err := s.Conversations.ControlPlan(ctx, j.Account, in.ID, in.MessageID, strings.TrimSuffix(in.Action, "_plan"))
		if err != nil {
			return nil, err
		}
		return plan.State, nil
	case "queue":
		return s.Conversations.MessageQueue(ctx, j.Account, in.ID)
	case "change_queue":
		if in.QueueAction != "resume" && in.QueueAction != "steer" && in.QueueAction != "remove" {
			return nil, host.ErrInvalid
		}
		return s.Conversations.ChangeQueue(ctx, j.Account, in.ID, in.MessageID, in.QueueAction, in.QueueVersion, (chats.DispatchSource{Run: j.Turn, Call: call}).ID())
	default:
		return nil, fmt.Errorf("%w: unknown conversation management action %q", host.ErrInvalid, in.Action)
	}
}

type managedQuestion struct {
	TurnID       string          `json:"turn_id"`
	Sequence     int64           `json:"sequence"`
	Asynchronous bool            `json:"asynchronous"`
	CanAnswer    bool            `json:"can_answer"`
	Questions    json.RawMessage `json:"questions"`
}

type managedMessage struct {
	Sequence, CreatedAt, Feedback, FeedbackRevision int64
	ID, ConversationID, TurnID, Role, Body, ReplyTo string
	SendKey, ChannelID, ChannelLabel                string
	Attachment                                      *chatlog.MessageAttachment
	DeliveryState, SourceAgentID, SourceName        string
	Callback, QuestionQuote                         string
	QuestionReplies                                 questiontool.Replies `json:",omitempty"`
	PlanProposal                                    bool
}

type ManagedConversation struct {
	Conversation         *ent.Conversation  `json:"conversation"`
	State                string             `json:"state"`
	TurnID               string             `json:"turn_id,omitempty"`
	Error                string             `json:"error,omitempty"`
	RequiresConfirmation bool               `json:"requires_confirmation"`
	PendingQuestions     []managedQuestion  `json:"pending_questions,omitempty"`
	Question             *managedQuestion   `json:"question,omitempty"`
	PendingPlan          *chats.ManagedPlan `json:"pending_plan,omitempty"`
	Plan                 *chats.ManagedPlan `json:"plan,omitempty"`
	PlanMessageID        string             `json:"plan_message_id,omitempty"`
	Messages             []managedMessage   `json:"messages"`
	HasOlder             bool               `json:"has_older"`
	Before               int64              `json:"next_before,omitempty"`
	Queue                chats.Queue        `json:"queue"`
}

func latestSessionRun(ctx context.Context, client *ent.Client, conversation string) (*ent.Run, error) {
	return client.Run.Query().Where(run.ConversationIDEQ(conversation), run.BackgroundTickEQ(false)).
		Order(ent.Desc(run.FieldStartedAt, run.FieldSequence)).First(ctx)
}

func (s *Service) InspectConversation(ctx context.Context, c *ent.Conversation, before int64) (ManagedConversation, error) {
	result := ManagedConversation{Conversation: c, State: "idle", Messages: []managedMessage{}}
	if before < 0 {
		return result, host.ErrInvalid
	}
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		if err := workspace.RequireSharedMemory(ctx, client, c.AccountID, c.ID); err != nil {
			return err
		}
		current, err := runevents.OwnedConversation(ctx, client, c.AccountID, c.ID)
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
			file, err := chatlog.MessageFile(row)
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
		latest, err := latestSessionRun(ctx, client, c.ID)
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
				CanAnswer: !current.Archived && !current.Locked, Questions: json.RawMessage(wait.Edges.Event.Body),
			}
			result.PendingQuestions = append(result.PendingQuestions, card)
			if !async && result.Question == nil {
				result.Question = &card
			}
		}
		approved, pendingPlan, err := chats.ReadPlans(ctx, client, current)
		if err != nil {
			return err
		}
		var actionable bool
		if pendingPlan != nil || approved != nil && (approved.State == checkpoint.PlanPaused || approved.State == checkpoint.PlanBlocked) {
			actionable, err = chats.PlanActionsEnabled(ctx, client, current)
			if err != nil {
				return err
			}
		}
		result.Plan = chats.DescribeManagedPlan(approved, current.PlanMode, actionable && pendingPlan == nil)
		result.PendingPlan = chats.DescribeManagedPlan(pendingPlan, current.PlanMode, actionable)
		if pendingPlan != nil {
			result.PlanMessageID = pendingPlan.ID
		}
		result.Queue, err = chats.ReadQueue(ctx, tx, c.ID)
		return err
	})
	return result, err
}

func (s *Service) recentSessionAnswers(ctx context.Context, c *ent.Conversation, before int64) (any, error) {
	view, err := s.InspectConversation(ctx, c, before)
	if err != nil {
		return nil, err
	}
	type answer struct {
		Turn       string `json:"turn_id"`
		Text       string `json:"text"`
		At         int64  `json:"created_at"`
		Request    string `json:"request"`
		Source     string `json:"source,omitempty"`
		SourceName string `json:"source_name,omitempty"`
	}
	answers := []answer{}
	for _, m := range view.Messages {
		if m.Role != "assistant" || m.SendKey != "" {
			continue
		}
		row, err := s.DB.Message.Query().Where(message.ConversationIDEQ(c.ID), message.TurnIDEQ(m.TurnID), message.IDLT(m.Sequence), message.SendKeyEQ(""), message.RoleIn("user", "clara", "channel")).Order(ent.Desc(message.FieldID)).First(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return nil, err
		}
		item := answer{Turn: m.TurnID, Text: m.Body, At: m.CreatedAt}
		if row != nil {
			item.Request = row.Body
			item.Source, item.SourceName = row.SourceAgentID, row.SourceName
			if row.ChannelSource != nil {
				item.Source, item.SourceName = row.ChannelSource.SenderID, row.ChannelSource.SenderName
			}
			if item.Source == "" {
				item.Source = row.Role
			}
		}
		answers = append(answers, item)
	}
	result := map[string]any{"id": c.ID, "state": view.State, "turn_id": view.TurnID, "answers": answers}
	if view.HasOlder {
		result["next_before"] = view.Before
	}
	return result, nil
}
