package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

var manageConversationsDescription = prompts.MustRender("tool-manage_conversations", nil)

type manageInput struct {
	Action           string            `json:"action" jsonschema:"list, create, inspect, send, stop, rename, pin, archive, restore, delete, configure, plan_mode, answer, approve_plan, queue, or change_queue"`
	ID               string            `json:"id,omitempty"`
	Title            string            `json:"title,omitempty"`
	Text             string            `json:"text,omitempty"`
	Archived         *bool             `json:"archived,omitempty" jsonschema:"list filter; omit to include archived conversations"`
	Before           int64             `json:"before,omitempty" jsonschema:"inspect messages before this sequence; zero for latest page"`
	Mode             string            `json:"mode,omitempty" jsonschema:"send mode: queue (default) or steer"`
	ReplyTo          string            `json:"reply_to,omitempty"`
	Attachments      []string          `json:"attachments,omitempty"`
	Pinned           *bool             `json:"pinned,omitempty"`
	ModelAlias       *string           `json:"model_alias,omitempty"`
	Effort           *string           `json:"reasoning_effort,omitempty"`
	Enabled          *bool             `json:"enabled,omitempty"`
	TurnID           string            `json:"turn_id,omitempty"`
	MessageID        string            `json:"message_id,omitempty"`
	QuestionSequence int64             `json:"question_sequence,omitempty"`
	Answers          map[string]string `json:"answers,omitempty"`
	QueueAction      string            `json:"queue_action,omitempty" jsonschema:"change_queue: resume, steer, remove; send: keep or clear paused queue"`
	QueueVersion     int64             `json:"queue_version,omitempty"`
}

func (s *Service) manageTool(j job) tool.Tool {
	base := tool.Func(tool.Definition{Name: "manage_conversations", Description: manageConversationsDescription, Effects: []tool.Effect{tool.EffectState}}, func(context.Context, manageInput) (tool.Result, error) { return tool.Result{}, nil })
	return callTool{Tool: base, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		var in manageInput
		if err := json.Unmarshal([]byte(call.Input), &in); err != nil {
			return tool.ErrorResult("会话管理参数无效"), nil
		}
		result, err := s.manage(ctx, j, call.ID, in)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return resultJSON(result)
	}}
}

func (s *Service) manage(ctx context.Context, j job, call string, in manageInput) (any, error) {
	if _, err := s.DB.Q.AgentResidentRunAuthorized(ctx, query.AgentResidentRunAuthorizedParams{RunID: j.turn, AgentID: j.conversation, AccountID: j.account}); err != nil {
		return nil, err
	}
	switch in.Action {
	case "list":
		items, err := s.DB.Q.ListManagedConversations(ctx, j.account)
		if err != nil {
			return nil, err
		}
		ordinary := []query.Conversation{}
		for _, item := range items {
			if in.Archived == nil || (item.Archived != 0) == *in.Archived {
				ordinary = append(ordinary, item)
			}
		}
		return ordinary, nil
	case "create":
		var selection ModelSelection
		if in.ModelAlias != nil {
			selection.Alias = *in.ModelAlias
		}
		if in.Effort != nil {
			selection.Effort = *in.Effort
		}
		return s.createConversation(ctx, j.account, in.Title, false, "", "", false, selection)
	case "send", "approve_plan":
		return s.dispatchMessage(ctx, j, call, in)
	}
	c, err := s.Get(ctx, j.account, in.ID)
	if err != nil {
		return nil, err
	}
	if c.Kind != "ordinary" {
		return nil, ErrNotOrdinary
	}
	if err := requireSharedMemory(ctx, s.DB.Q, j.account, c.ID); err != nil {
		return nil, err
	}
	if in.Action == "inspect" {
		return s.inspectConversation(ctx, c, in.Before)
	}
	if c.Archived != 0 && in.Action != "restore" {
		return nil, ErrArchived
	}
	switch in.Action {
	case "stop":
		return "stopped", s.Stop(ctx, j.account, in.ID, true, in.TurnID)
	case "rename":
		return s.Update(ctx, j.account, in.ID, &in.Title, nil, nil, true)
	case "pin":
		if in.Pinned == nil {
			return nil, ErrInvalid
		}
		return s.SetPresentation(ctx, j.account, in.ID, Presentation{Pinned: in.Pinned})
	case "configure":
		if in.ModelAlias == nil && in.Effort == nil {
			return nil, ErrInvalid
		}
		return s.SetPresentation(ctx, j.account, in.ID, Presentation{ModelAlias: in.ModelAlias, Effort: in.Effort})
	case "plan_mode":
		if in.Enabled == nil {
			return nil, ErrInvalid
		}
		return "updated", s.SetPlanMode(ctx, j.account, in.ID, *in.Enabled)
	case "archive", "restore":
		archive := in.Action == "archive"
		return s.Update(ctx, j.account, in.ID, nil, &archive, nil, true)
	case "delete":
		return "deleted", s.Delete(ctx, j.account, in.ID, true)
	case "answer":
		return "answered", s.Answer(ctx, j.account, in.ID, in.TurnID, in.QuestionSequence, in.Answers, QuestionAnswerOptions{syncOnly: true})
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
	Sequence  int64           `json:"sequence"`
	Questions json.RawMessage `json:"questions"`
}

type managedConversation struct {
	Conversation         query.Conversation `json:"conversation"`
	State                string             `json:"state"`
	TurnID               string             `json:"turn_id,omitempty"`
	Error                string             `json:"error,omitempty"`
	RequiresConfirmation bool               `json:"requires_confirmation"`
	Messages             []query.Message    `json:"messages"`
	HasOlder             bool               `json:"has_older"`
	Before               int64              `json:"next_before,omitempty"`
	Question             *managedQuestion   `json:"question,omitempty"`
	PlanMessageID        string             `json:"plan_message_id,omitempty"`
	Queue                Queue              `json:"queue"`
}

func (s *Service) inspectConversation(ctx context.Context, c query.Conversation, before int64) (managedConversation, error) {
	result := managedConversation{Conversation: c, State: "idle", Messages: []query.Message{}}
	if before < 0 {
		return result, ErrInvalid
	}
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if err := requireSharedMemory(ctx, q, c.AccountID, c.ID); err != nil {
			return err
		}
		messages, err := q.ManagedTimeline(ctx, query.ManagedTimelineParams{ConversationID: c.ID, Before: before})
		if err != nil {
			return err
		}
		result.Messages = append(result.Messages, messages...)
		if len(messages) > 0 {
			result.Before = messages[0].Sequence
			hasOlder, err := query.New(tx).AgentHasOlderMessages(ctx, query.AgentHasOlderMessagesParams{ConversationID: c.ID, Sequence: result.Before})
			if err != nil {
				return err
			}
			result.HasOlder = hasOlder != 0
		}
		latestRun, err := query.New(tx).AgentLatestOrdinaryRun(ctx, c.ID)
		if err == nil {
			result.TurnID, result.State, result.Error, result.RequiresConfirmation = latestRun.ID, latestRun.State, latestRun.Error, latestRun.RequiresConfirmation != 0
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		pendingQuestion, err := query.New(tx).AgentPendingQuestion(ctx, c.ID)
		if err == nil {
			result.Question = &managedQuestion{Sequence: pendingQuestion.Sequence, Questions: json.RawMessage(pendingQuestion.Body)}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		latest, err := query.New(tx).AgentLatestMessagePlan(ctx, c.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if c.PlanMode != 0 && latest.PlanProposal != 0 && result.State == "completed" {
			result.PlanMessageID = latest.ID
		}
		result.Queue, err = ReadQueue(ctx, tx, c.ID)
		return err
	})
	return result, err
}
