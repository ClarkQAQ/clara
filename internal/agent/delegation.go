package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
)

type dispatchSource struct {
	Agent, Run, Call string
	Approve          bool
}

func (d dispatchSource) ID() string {
	return fmt.Sprintf("dispatch_%x", sha256.Sum256([]byte(d.Run+"\x00"+d.Call)))
}

type DispatchReceipt struct {
	ID        string `json:"dispatch_id"`
	MessageID string `json:"message_id"`
	TurnID    string `json:"turn_id,omitempty"`
	Status    string `json:"status"`
}

type DelegationEvent struct {
	DispatchID       string              `json:"dispatch_id"`
	ConversationID   string              `json:"conversation_id"`
	Title            string              `json:"title"`
	TurnID           string              `json:"turn_id,omitempty"`
	MessageID        string              `json:"message_id"`
	Status           string              `json:"status"`
	Read             bool                `json:"read"`
	Answer           string              `json:"answer,omitempty"`
	Error            string              `json:"error,omitempty"`
	Attachments      []MessageAttachment `json:"attachments,omitempty"`
	QuestionSequence int64               `json:"question_sequence,omitempty"`
	Questions        json.RawMessage     `json:"questions,omitempty"`
}

func (s *Service) dispatchMessage(ctx context.Context, j job, call string, in manageInput) (DispatchReceipt, error) {
	source := &dispatchSource{Agent: j.conversation, Run: j.turn, Call: call, Approve: in.Action == "approve_plan"}
	result := DispatchReceipt{ID: source.ID()}
	if call == "" {
		return result, ErrInvalid
	}
	mode := in.Mode
	if mode == "" {
		mode = "queue"
	}
	text, reply := in.Text, in.ReplyTo
	if source.Approve {
		text, reply, mode = "是的，实施此计划", in.MessageID, "steer"
		if reply == "" {
			return result, ErrInvalid
		}
	}
	paths := make([]string, len(in.Attachments))
	for i, p := range in.Attachments {
		target, err := agentfs.ResolveWorkspace(p, "local:///mnt/space", "")
		if err != nil || target.Scheme != "local" {
			return result, ErrInvalid
		}
		var ok bool
		paths[i], ok = agentfs.StoragePath("", target.Path)
		if !ok {
			return result, ErrInvalid
		}
	}
	value, err := s.submit(ctx, j.account, in.ID, SubmitInput{Text: text, ReplyTo: reply, RequestID: source.ID(), Mode: mode, Paths: paths, QueueAction: in.QueueAction, QueueVersion: in.QueueVersion}, source)
	result.MessageID, result.TurnID, result.Status = value.MessageID, value.TurnID, value.Status
	return result, err
}

func dispatchHash(conversation string, raw []byte, approve bool) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%t\x00%s", conversation, approve, raw))))
}

func delegationEvent(ctx context.Context, tx *sql.Tx, eventID, owner string, event DelegationEvent) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if err := query.New(tx).InsertAgentDelegationEvent(ctx, query.InsertAgentDelegationEventParams{ID: eventID, AgentID: owner, Body: string(raw), CreatedAt: now()}); err != nil {
		return err
	}
	if err := query.New(tx).InsertAgentDelegationCallback(ctx, query.InsertAgentDelegationCallbackParams{ID: eventID, ConversationID: owner, Body: event.Title + " · " + event.Status, Callback: string(raw), CreatedAt: now()}); err != nil {
		return err
	}
	if err := query.New(tx).TouchAgentConversation(ctx, query.TouchAgentConversationParams{UpdatedAt: now(), ID: owner}); err != nil {
		return err
	}
	return insertEvent(ctx, tx, owner, "", "message", eventID)
}

func finishDelegations(ctx context.Context, tx *sql.Tx, turn, status, answer, detail string) error {
	rows, err := query.New(tx).AgentRunDelegations(ctx, turn)
	if err != nil {
		return err
	}
	type pending struct {
		owner string
		event DelegationEvent
	}
	var items []pending
	for _, row := range rows {
		item := pending{event: DelegationEvent{TurnID: turn, Status: status, Answer: answer, Error: detail}}
		item.event.DispatchID, item.owner, item.event.ConversationID, item.event.Title, item.event.MessageID, item.event.Read = row.ID, row.SourceAgentID, row.TargetID, row.TargetTitle, row.MessageID, row.Delivered != 0
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil
	}
	files, err := turnAttachments(ctx, tx, turn)
	if err != nil {
		return err
	}
	for _, item := range items {
		if !item.event.Read && status == "completed" {
			if err := query.New(tx).UnlinkAgentDelegationRun(ctx, item.event.DispatchID); err != nil {
				return err
			}
			continue
		}
		if !item.event.Read {
			item.event.Status, item.event.Answer, item.event.Error = "canceled", "", "执行已结束，委派指令尚未读取"
		} else {
			item.event.Attachments = files
		}
		if err := finishDelegation(ctx, tx, item.owner, item.event); err != nil {
			return err
		}
		if !item.event.Read {
			if err := query.New(tx).DeleteAgentRunInput(ctx, query.DeleteAgentRunInputParams{TurnID: turn, MessageID: item.event.MessageID}); err != nil {
				return err
			}
			if err := query.New(tx).RemoveAgentSubmission(ctx, item.event.MessageID); err != nil {
				return err
			}
		}
	}
	return nil
}

func finishDelegation(ctx context.Context, tx *sql.Tx, owner string, event DelegationEvent) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	n, err := query.New(tx).FinishAgentDelegation(ctx, query.FinishAgentDelegationParams{Status: event.Status, Result: string(raw), FinishedAt: now(), ID: event.DispatchID})
	if err != nil || n == 0 {
		return err
	}
	return delegationEvent(ctx, tx, event.DispatchID+":terminal", owner, event)
}

func cancelDelegations(ctx context.Context, tx *sql.Tx, conversation, message, detail string) error {
	rows, err := query.New(tx).AgentCancelableDelegations(ctx, query.AgentCancelableDelegationsParams{ConversationID: conversation, MessageID: message})
	if err != nil {
		return err
	}
	type pending struct {
		owner string
		event DelegationEvent
	}
	var items []pending
	for _, row := range rows {
		item := pending{event: DelegationEvent{ConversationID: conversation, Status: "canceled", Error: detail}}
		item.event.DispatchID, item.owner, item.event.Title, item.event.MessageID, item.event.TurnID = row.ID, row.SourceAgentID, row.TargetTitle, row.MessageID, row.TurnID
		items = append(items, item)
	}
	for _, item := range items {
		if err := finishDelegation(ctx, tx, item.owner, item.event); err != nil {
			return err
		}
		if err := query.New(tx).RemoveAgentSubmission(ctx, item.event.MessageID); err != nil {
			return err
		}
	}
	return nil
}

func turnAttachments(ctx context.Context, tx *sql.Tx, turn string) ([]MessageAttachment, error) {
	rows, err := query.New(tx).AgentRunAttachments(ctx, turn)
	if err != nil {
		return nil, err
	}
	var result []MessageAttachment
	for _, row := range rows {
		var role, body, raw string
		role, body, raw = row.Role, row.Body, row.Attachments
		if role == "attachment" {
			var file MessageAttachment
			if err := json.Unmarshal([]byte(body), &file); err != nil {
				return nil, err
			}
			result = append(result, file)
		} else {
			var files []MessageAttachment
			if err := json.Unmarshal([]byte(raw), &files); err != nil {
				return nil, err
			}
			result = append(result, files...)
		}
	}
	return result, nil
}

func recoverDispatches(ctx context.Context, reader query.DBTX, run string, state *checkpoint) error {
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ToolName != "manage_conversations" {
				continue
			}
			if _, exists := state.Results[call.ToolCallID]; exists {
				continue
			}
			var in manageInput
			if json.Unmarshal([]byte(call.Input), &in) != nil || (in.Action != "send" && in.Action != "approve_plan") {
				continue
			}
			var receipt DispatchReceipt
			saved, err := query.New(reader).AgentDelegationReceipt(ctx, query.AgentDelegationReceiptParams{SourceRunID: run, CallID: call.ToolCallID})
			if err == nil {
				receipt.ID, receipt.MessageID, receipt.TurnID, receipt.Status = saved.ID, saved.MessageID, saved.TurnID, saved.Status
			}
			if errors.Is(err, sql.ErrNoRows) {
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if err != nil {
				return err
			}
			raw, err := json.Marshal(receipt)
			if err != nil {
				return err
			}
			if state.Results == nil {
				state.Results = map[string]model.Message{}
			}
			state.Results[call.ToolCallID] = model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: string(raw)}}}}
		}
	}
	return nil
}
