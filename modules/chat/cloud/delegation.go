package conversation

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversationplan"
	"clara/ent/cloud/delegation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	"clara/internal/apperror"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/tool/session"
	"clara/pkg/tool/subagent"
	"clara/pkg/util/id"
)

type DispatchSource struct {
	Agent, Run, Call          string
	Approve, Revise, Ordinary bool
	Request                   AssignmentRequest
	replacedUnread            bool
}

func (d DispatchSource) ID() string {
	return id.Derive("dispatch", "agent_call", d.Run+"\x00"+d.Call)
}

type DispatchReceipt struct {
	ID           string       `json:"dispatch_id"`
	MessageID    string       `json:"message_id"`
	TurnID       string       `json:"turn_id,omitempty"`
	Status       string       `json:"status"`
	PendingPlan  *ManagedPlan `json:"pending_plan,omitempty"`
	QueueVersion int64        `json:"queue_version,omitempty"`
}

type DelegationEvent struct {
	Observations     []subagent.Observation      `json:"observations,omitempty"`
	ReportID         string                      `json:"report_id,omitempty"`
	Revision         int64                       `json:"revision,omitempty"`
	Review           string                      `json:"review,omitempty"`
	Conclusion       string                      `json:"conclusion,omitempty"`
	OutputRef        string                      `json:"output_ref,omitempty"`
	Unverified       []string                    `json:"unverified,omitempty"`
	DispatchID       string                      `json:"dispatch_id"`
	ConversationID   string                      `json:"conversation_id"`
	Title            string                      `json:"title"`
	TurnID           string                      `json:"turn_id,omitempty"`
	MessageID        string                      `json:"message_id"`
	Status           string                      `json:"status"`
	Read             bool                        `json:"read"`
	PendingPlan      *ManagedPlan                `json:"pending_plan,omitempty"`
	Plan             *ManagedPlan                `json:"plan,omitempty"`
	Answer           string                      `json:"answer,omitempty"`
	Error            string                      `json:"error,omitempty"`
	Attachments      []chatlog.MessageAttachment `json:"attachments,omitempty"`
	QuestionSequence int64                       `json:"question_sequence,omitempty"`
	Questions        json.RawMessage             `json:"questions,omitempty"`
}

func (d DispatchSource) hash(conversation string, raw []byte) string {
	if !d.Request.empty() {
		raw = append(append(raw, 0), host.PromptJSON(d.Request)...)
	}
	kind := strconv.FormatBool(d.Approve)
	if d.Revise {
		kind = "revise"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s", conversation, kind, raw))))
}

func delegationEvent(ctx context.Context, db *store.Store, tx *ent.Tx, eventID, owner string, event DelegationEvent) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	event.Error, _ = apperror.Decode(event.Error)
	if plan := cmp.Or(event.PendingPlan, event.Plan); plan != nil {
		refs, err := chatlog.LoadModelMessageReferences(ctx, tx.Message.Query().Where(message.ConversationIDEQ(event.ConversationID)), []string{plan.MessageID})
		if err != nil {
			return err
		}
		event.Plan = event.Plan.ForModel(refs)
		event.PendingPlan = event.PendingPlan.ForModel(refs)
	}
	modelEvent, err := json.Marshal(event)
	if err != nil {
		return err
	}
	chat, err := db.LockConversation(ctx, tx, owner)
	if err != nil {
		return err
	}
	residentID, err := tx.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(owner)).OnlyID(ctx)
	if err != nil {
		return err
	}
	eventID = id.Derive("msg", "delegation_event", eventID)
	at := host.Now()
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
	_, err = db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: owner, Kind: "message", Body: eventID, CreatedAt: at,
	})
	if err == nil {
		db.NotifyAccountActivityAfterCommit(tx, chat.AccountID)
	}
	return err
}

// A proposal can block Clara's queued input even when the active turn was
// started by the user. A read delegation already gets the proposal on completion.
func notifyQueuedPlan(ctx context.Context, db *store.Store, tx *ent.Tx, reply *ent.Message, plan *ent.ConversationPlan) error {
	pending := tx.Delegation.Query().Where(delegation.TargetIDEQ(reply.ConversationID), delegation.StatusEQ("pending"),
		delegation.TurnIDIn("", reply.TurnID))
	first, err := pending.Clone().Order(ent.Asc(delegation.FieldCreatedAt, delegation.FieldID)).First(ctx)
	if err != nil {
		return ent.MaskNotFound(err)
	}
	keys, err := pending.Where(delegation.TurnIDEQ(reply.TurnID)).Select(delegation.FieldMessageID).Strings(ctx)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(keys, 200) {
		delivered, err := tx.TurnInput.Query().Where(turninput.DeliveredEQ(true),
			turninput.HasMessageWith(message.KeyIn(batch...))).Exist(ctx)
		if err != nil || delivered {
			return err
		}
	}
	chat, err := tx.Conversation.Get(ctx, reply.ConversationID)
	if err != nil {
		return err
	}
	return delegationEvent(ctx, db, tx, plan.ID+":pending_plan", first.SourceAgentID, DelegationEvent{
		DispatchID: first.ID, ConversationID: chat.ID, Title: chat.Title, MessageID: first.MessageID,
		Status: "waiting_for_plan", PendingPlan: DescribeManagedPlan(plan, chat.PlanMode, true),
	})
}

func FinishDelegations(ctx context.Context, db *store.Store, tx *ent.Tx, turn, status, answer, detail string, continuationSequence int64, history ...model.Message) error {
	rows, err := tx.Delegation.Query().Where(delegation.TurnIDEQ(turn), delegation.StatusEQ("pending")).
		Order(delegation.ByID()).All(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	files, err := turnAttachments(ctx, tx, turn)
	if err != nil {
		return err
	}
	target, err := tx.Conversation.Get(ctx, rows[0].TargetID)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	var plan *ManagedPlan
	if target != nil {
		row, err := tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(target.ID),
			conversationplan.Or(conversationplan.IDEQ(chatlog.AnswerMessageKey(turn)), conversationplan.TurnIDEQ(turn))).
			Select(conversationplan.FieldState, conversationplan.FieldTurnID, conversationplan.FieldSummary).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		plan = DescribeManagedPlan(row, target.PlanMode, status != "interrupted")
	}
	for _, row := range rows {
		read, err := tx.TurnInput.Query().Where(turninput.DeliveredEQ(true),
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
		if target != nil {
			title = target.Title
		}
		event := DelegationEvent{
			DispatchID: row.ID, ConversationID: row.TargetID, MessageID: row.MessageID,
			Title: title, TurnID: turn, Status: status, Answer: answer, Error: detail, Read: read,
		}
		if read {
			event.Attachments = files
			for i, msg := range history {
				if msg.Metadata != nil && msg.Metadata.DispatchMessageID == row.MessageID {
					event.Observations = subagent.ObservedChecks(history[i+1:])
					break
				}
			}
			if plan != nil && plan.State == checkpoint.PlanPending {
				event.PendingPlan = plan
			} else {
				event.Plan = plan
			}
		} else {
			event.Status, event.Answer, event.Error = "canceled", "", host.StoredStatus("delegation_input_unread", "The run ended before the delegation was read.")
		}
		if err := finishDelegation(ctx, db, tx, row.SourceAgentID, event, continuationSequence); err != nil {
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

func finishDelegation(ctx context.Context, db *store.Store, tx *ent.Tx, owner string, event DelegationEvent, continuationSequence int64) error {
	key := event.DispatchID + ":terminal"
	if continuationSequence > 0 {
		key += ":" + strconv.FormatInt(continuationSequence, 10)
	}
	row, err := tx.Delegation.Get(ctx, event.DispatchID)
	if err != nil {
		return err
	}
	a, err := DecodeAssignment(row)
	if err != nil {
		return err
	}
	event.ReportID = id.Derive("msg", "delegation_event", key)
	event.Revision = a.Revision
	valid, err := AssignmentSourcesCurrent(ctx, tx.Client(), owner, a)
	if err != nil {
		return err
	}
	if valid && a.Revision != 0 && event.Read {
		target, err := tx.Conversation.Get(ctx, row.TargetID)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		valid = target == nil || target.GroupID == a.Project
	}
	if event.Answer != "" {
		event.OutputRef = msgcontract.ReportOutputPrefix + event.ReportID
	}
	switch {
	case !valid || !event.Read || row.SupersededBy != "" || event.Status == "stopped" || event.Status == "canceled" || event.Status == "interrupted" || event.PendingPlan != nil:
		event.Review = "expired"
	case len(a.Acceptance) != 0:
		event.Review = "pending"
		event.Unverified = a.Acceptance
	default:
		event.Review = "recorded"
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	n, err := tx.Delegation.Update().Where(delegation.IDEQ(event.DispatchID), delegation.StatusEQ("pending")).
		SetStatus(event.Status).SetResult(string(raw)).SetFinishedAt(host.Now()).Save(ctx)
	if err != nil || n == 0 {
		return err
	}
	if err := tx.DelegationReport.Create().SetID(event.ReportID).SetDispatchID(row.ID).SetState(event.Review).Exec(ctx); err != nil {
		return err
	}
	return delegationEvent(ctx, db, tx, key, owner, event)
}

// continueDelegations identifies read inputs whose result can receive a follow-up callback.
func ContinueDelegations(ctx context.Context, tx *ent.Tx, current *ent.Run) ([]string, bool, error) {
	rows, err := tx.Delegation.Query().Where(delegation.TurnIDEQ(current.ID), delegation.StatusNEQ("pending")).All(ctx)
	if err != nil {
		return nil, false, err
	}
	var reopen []string
	previous := make(map[string]string)
	obsolete := make(map[string]bool)
	for _, row := range rows {
		var result DelegationEvent
		if err := json.Unmarshal([]byte(row.Result), &result); err != nil || result.DispatchID != row.ID ||
			result.TurnID != current.ID || result.MessageID != row.MessageID || result.Status != row.Status ||
			result.ConversationID != current.ConversationID || row.TargetID != current.ConversationID {
			return nil, false, nil
		}
		if row.SupersededBy != "" {
			previous[row.SupersededBy] = row.ID
			if result.Read {
				obsolete[row.ID] = true
			}
			continue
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
		a, err := DecodeAssignment(row)
		if err != nil {
			return nil, false, err
		}
		if a.Revision > 0 {
			chat, err := tx.Conversation.Get(ctx, row.TargetID)
			if err != nil || chat.GroupID != a.Project {
				return nil, false, err
			}
			valid, err := AssignmentSourcesCurrent(ctx, tx.Client(), row.SourceAgentID, a)
			if err != nil || !valid {
				return nil, false, err
			}
		}
		reopen = append(reopen, row.ID)
	}
	// A checkpoint containing a replaced instruction is only usable when it
	// also contains the correction that superseded it.
	for _, active := range reopen {
		for id := previous[active]; id != ""; id = previous[id] {
			delete(obsolete, id)
		}
	}
	return reopen, len(obsolete) == 0, nil
}

func cancelDelegations(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, messageID, detail string) error {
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
		if err := finishDelegation(ctx, db, tx, row.SourceAgentID, event, 0); err != nil {
			return err
		}
		if err := tx.Submission.Update().Where(submission.KeyEQ(row.MessageID)).SetStatus(submission.StatusRemoved).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func turnAttachments(ctx context.Context, tx *ent.Tx, turn string) ([]chatlog.MessageAttachment, error) {
	rows, err := tx.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant"), message.AttachmentNotNil()).
		Order(message.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	var result []chatlog.MessageAttachment
	for _, row := range rows {
		file, err := chatlog.MessageFile(row)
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
	if err := result.readQueueState(ctx, client, pending.TargetID); err != nil {
		return result, err
	}
	return result, nil
}

func (r *DispatchReceipt) readQueueState(ctx context.Context, client *ent.Client, owner string) error {
	if r.Status != "queued" {
		return nil
	}
	chat, err := client.Conversation.Get(ctx, owner)
	if err != nil {
		return err
	}
	r.QueueVersion = chat.QueueVersion
	pending, err := pendingConversationPlan(ctx, client, chat)
	if err != nil || pending == nil {
		return err
	}
	actionable, err := PlanActionsEnabled(ctx, client, chat)
	if err != nil {
		return err
	}
	r.PendingPlan = DescribeManagedPlan(pending, chat.PlanMode, actionable)
	return nil
}

func ModelDispatchReceipt(ctx context.Context, query *ent.MessageQuery, receipt DispatchReceipt) (DispatchReceipt, error) {
	var keys []string
	if receipt.PendingPlan != nil {
		keys = append(keys, receipt.PendingPlan.MessageID)
	}
	if receipt.MessageID != "" && !strings.HasPrefix(receipt.MessageID, "msg_") {
		keys = append(keys, receipt.MessageID)
	}
	if len(keys) == 0 {
		return receipt, nil
	}
	refs, err := chatlog.LoadModelMessageReferences(ctx, query, keys)
	if err != nil {
		return receipt, err
	}
	receipt.MessageID = refs.Reference(receipt.MessageID)
	receipt.PendingPlan = receipt.PendingPlan.ForModel(refs)
	return receipt, nil
}

func RecoverDispatches(ctx context.Context, reader *ent.Client, run string, state *checkpoint.State) error {
	for _, item := range state.Staged {
		for _, part := range item.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted || call.ToolName != "clara__session__send" {
				continue
			}
			if state.SavedToolResult(call.ToolCallID).Output != nil {
				continue
			}
			var in session.Input
			if json.Unmarshal([]byte(call.Input), &in) != nil || in.UserInput != nil || len(in.SkippedQuestionIDs) > 0 || in.PlanAction == "discard" || in.PlanAction == "resume" {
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
			receipt, err = ModelDispatchReceipt(ctx, reader.Message.Query().Where(message.ConversationIDEQ(saved.TargetID)), receipt)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(receipt)
			if err != nil {
				return err
			}
			state.SaveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: string(raw)}})
		}
	}
	return nil
}
