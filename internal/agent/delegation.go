package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"clara/internal/agentfs"
	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/delegation"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/ent/residentevent"
	"clara/internal/db/ent/submission"
	"clara/internal/db/ent/turninput"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/pkg/model"
)

type dispatchSource struct {
	Agent, Run, Call string
	Approve          bool
}

func (d dispatchSource) ID() string {
	return id.Derive("dispatch", "agent_call", d.legacyID())
}

func (d dispatchSource) legacyID() string {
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
		text, reply, mode = defaultApprovalText, in.MessageID, "steer"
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
	value, err := s.submit(ctx, j.account, in.ID, SubmitInput{Text: text, ReplyTo: reply, RequestID: source.legacyID(), Mode: mode, Paths: paths, QueueAction: in.QueueAction, QueueVersion: in.QueueVersion}, source)
	if value.dispatchID != "" {
		result.ID = value.dispatchID
	}
	result.MessageID, result.TurnID, result.Status = value.MessageID, value.TurnID, value.Status
	return result, err
}

func dispatchHash(conversation string, raw []byte, approve bool) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%t\x00%s", conversation, approve, raw))))
}

func legacyApprovalDispatchHash(conversation string, input SubmitInput) string {
	input.Text = legacyApprovalText
	raw, err := json.Marshal(input)
	if err != nil {
		return ""
	}
	return dispatchHash(conversation, raw, true)
}

func delegationEvent(ctx context.Context, store *entstore.Store, tx *ent.Tx, eventID, owner string, event DelegationEvent) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	event.Error, _ = apperror.Decode(event.Error)
	modelEvent, err := json.Marshal(event)
	if err != nil {
		return err
	}
	chat, err := store.LockConversation(ctx, tx, owner)
	if err != nil {
		return err
	}
	residentID, err := tx.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(owner)).OnlyID(ctx)
	if err != nil {
		return err
	}
	legacy, err := tx.ResidentEvent.Query().Where(residentevent.KeyEQ(eventID)).Exist(ctx)
	if err != nil {
		return err
	}
	if !legacy {
		eventID = id.Derive("msg", "delegation_event", eventID)
	}
	at := now()
	if err := tx.ResidentEvent.Create().SetKey(eventID).SetAgentID(residentID).SetRunID("").
		SetKind("delegation").SetBody(string(modelEvent)).SetCreatedAt(at).
		OnConflictColumns(residentevent.FieldKey).Ignore().Exec(ctx); err != nil {
		return err
	}
	if err := tx.Message.Create().SetKey(eventID).SetConversationID(owner).SetTurnID("").
		SetRole("callback").SetBody(event.Title + " · " + event.Status).SetCallback(string(raw)).SetCreatedAt(at).
		OnConflictColumns(message.FieldKey).Ignore().Exec(ctx); err != nil {
		return err
	}
	if err := tx.Conversation.UpdateOneID(owner).SetUpdatedAt(at).Exec(ctx); err != nil {
		return err
	}
	_, err = store.AppendTimeline(ctx, tx, entstore.TimelineEvent{
		ConversationID: owner, Kind: "message", Body: eventID, CreatedAt: at,
	})
	if err == nil {
		store.NotifyAccountActivityAfterCommit(tx, chat.AccountID)
	}
	return err
}

func finishDelegations(ctx context.Context, store *entstore.Store, tx *ent.Tx, turn, status, answer, detail string, continuationSequence int64) error {
	rows, err := tx.Delegation.Query().Where(delegation.TurnIDEQ(turn), delegation.StatusEQ("pending")).
		Order(delegation.ByID()).All(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	files, err := turnAttachments(ctx, tx, turn)
	if err != nil {
		return err
	}
	for _, row := range rows {
		read, err := tx.TurnInput.Query().Where(turninput.TurnIDEQ(turn), turninput.DeliveredEQ(true),
			turninput.HasMessageWith(message.KeyEQ(row.MessageID))).Exist(ctx)
		if err != nil {
			return err
		}
		if !read && status == "completed" {
			if err := tx.Delegation.UpdateOneID(row.ID).SetTurnID("").Exec(ctx); err != nil {
				return err
			}
			continue
		}
		title := row.TargetTitle
		target, err := tx.Conversation.Get(ctx, row.TargetID)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if target != nil {
			title = target.Title
		}
		event := DelegationEvent{
			DispatchID: row.ID, ConversationID: row.TargetID, MessageID: row.MessageID,
			Title: title, TurnID: turn, Status: status, Answer: answer, Error: detail, Read: read,
		}
		if read {
			event.Attachments = files
		} else {
			event.Status, event.Answer, event.Error = "canceled", "", storedStatus("delegation_input_unread", "The run ended before the delegation was read.")
		}
		if err := finishDelegation(ctx, store, tx, row.SourceAgentID, event, continuationSequence); err != nil {
			return err
		}
		if !read {
			if _, err := tx.TurnInput.Delete().Where(turninput.TurnIDEQ(turn),
				turninput.HasMessageWith(message.KeyEQ(row.MessageID))).Exec(ctx); err != nil {
				return err
			}
			if err := tx.Submission.Update().Where(submission.KeyEQ(row.MessageID)).SetStatus(submission.StatusRemoved).Exec(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func finishDelegation(ctx context.Context, store *entstore.Store, tx *ent.Tx, owner string, event DelegationEvent, continuationSequence int64) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	n, err := tx.Delegation.Update().Where(delegation.IDEQ(event.DispatchID), delegation.StatusEQ("pending")).
		SetStatus(event.Status).SetResult(string(raw)).SetFinishedAt(now()).Save(ctx)
	if err != nil || n == 0 {
		return err
	}
	key := event.DispatchID + ":terminal"
	if continuationSequence > 0 {
		key += ":" + strconv.FormatInt(continuationSequence, 10)
	}
	return delegationEvent(ctx, store, tx, key, owner, event)
}

// continueDelegations identifies read inputs whose result can receive a follow-up callback.
func continueDelegations(ctx context.Context, tx *ent.Tx, current *ent.Run) ([]string, bool, error) {
	rows, err := tx.Delegation.Query().Where(delegation.TurnIDEQ(current.ID), delegation.StatusNEQ("pending")).All(ctx)
	if err != nil {
		return nil, false, err
	}
	var reopen []string
	for _, row := range rows {
		var result DelegationEvent
		if err := json.Unmarshal([]byte(row.Result), &result); err != nil || result.DispatchID != row.ID ||
			result.TurnID != current.ID || result.MessageID != row.MessageID || result.Status != row.Status ||
			result.ConversationID != current.ConversationID || row.TargetID != current.ConversationID {
			return nil, false, nil
		}
		if row.Status == "canceled" && !result.Read {
			_, detail := apperror.Decode(result.Error)
			if detail.Reason == "delegation_input_unread" {
				continue
			}
		}
		if row.Status != string(current.State) || !result.Read || result.Error != current.Error {
			return nil, false, nil
		}
		read, err := tx.TurnInput.Query().Where(turninput.TurnIDEQ(current.ID), turninput.DeliveredEQ(true),
			turninput.HasMessageWith(message.KeyEQ(row.MessageID))).Exist(ctx)
		if err != nil || !read {
			return nil, false, err
		}
		reopen = append(reopen, row.ID)
	}
	return reopen, true, nil
}

func cancelDelegations(ctx context.Context, store *entstore.Store, tx *ent.Tx, conversation, messageID, detail string) error {
	pending := tx.Submission.Query().Where(submission.ConversationIDEQ(conversation), submission.StatusEQ(submission.StatusQueued))
	if messageID != "" {
		pending.Where(submission.KeyEQ(messageID))
	}
	keys, err := pending.Select(submission.FieldKey).Strings(ctx)
	if err != nil || len(keys) == 0 {
		return err
	}
	rows, err := tx.Delegation.Query().Where(delegation.TargetIDEQ(conversation), delegation.StatusEQ("pending"),
		delegation.MessageIDIn(keys...)).Order(delegation.ByID()).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		event := DelegationEvent{
			DispatchID: row.ID, ConversationID: conversation, Title: row.TargetTitle, MessageID: row.MessageID,
			TurnID: row.TurnID, Status: "canceled", Error: detail,
		}
		if err := finishDelegation(ctx, store, tx, row.SourceAgentID, event, 0); err != nil {
			return err
		}
		if err := tx.Submission.Update().Where(submission.KeyEQ(row.MessageID)).SetStatus(submission.StatusRemoved).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func turnAttachments(ctx context.Context, tx *ent.Tx, turn string) ([]MessageAttachment, error) {
	rows, err := tx.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant"), message.AttachmentNotNil()).
		Order(message.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	var result []MessageAttachment
	for _, row := range rows {
		file, err := MessageFile(row)
		if err != nil {
			return nil, err
		}
		if file != nil {
			result = append(result, *file)
		}
	}
	return result, nil
}

func readDelegationReceipt(ctx context.Context, client *ent.Client, pending *ent.Delegation) (DispatchReceipt, error) {
	result := DispatchReceipt{ID: pending.ID, MessageID: pending.MessageID, TurnID: pending.TurnID, Status: pending.Status}
	if pending.Status == "pending" {
		result.Status = "queued"
		input, err := client.Submission.Query().Where(submission.KeyEQ(pending.MessageID)).Only(ctx)
		if err == nil {
			result.Status = string(input.Status)
		}
		if err != nil && !ent.IsNotFound(err) {
			return result, err
		}
	}
	return result, nil
}

func modelDispatchReceipt(ctx context.Context, query *ent.MessageQuery, receipt DispatchReceipt) (DispatchReceipt, error) {
	if receipt.MessageID == "" || strings.HasPrefix(receipt.MessageID, "msg_") {
		return receipt, nil
	}
	refs, err := loadModelMessageReferences(ctx, query, []string{receipt.MessageID})
	if err != nil {
		return receipt, err
	}
	receipt.MessageID = refs.reference(receipt.MessageID)
	return receipt, nil
}

func recoverDispatches(ctx context.Context, reader *ent.Client, run string, state *checkpoint) error {
	for _, item := range state.Staged {
		for _, part := range item.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted || call.ToolName != "manage_conversations" {
				continue
			}
			if state.savedToolResult(call.ToolCallID).Output != nil {
				continue
			}
			var in manageInput
			if json.Unmarshal([]byte(call.Input), &in) != nil || (in.Action != "send" && in.Action != "approve_plan") {
				continue
			}
			saved, err := reader.Delegation.Query().Where(delegation.SourceRunIDEQ(run), delegation.CallIDEQ(call.ToolCallID)).Only(ctx)
			if ent.IsNotFound(err) {
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if err != nil {
				return err
			}
			receipt, err := readDelegationReceipt(ctx, reader, saved)
			if err != nil {
				return err
			}
			receipt, err = modelDispatchReceipt(ctx, reader.Message.Query().Where(message.ConversationIDEQ(saved.TargetID)), receipt)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(receipt)
			if err != nil {
				return err
			}
			state.saveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: string(raw)}})
		}
	}
	return nil
}
