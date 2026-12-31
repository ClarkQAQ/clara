package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/delegation"
	report "clara/ent/cloud/delegationreport"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentevent"
	"clara/internal/apperror"
	msgcontract "clara/internal/selected/channels/agent/contract"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
	"clara/pkg/util/id"
)

func matchingReportReceipt(saved json.RawMessage, in chatlog.SendOutput) bool {
	var prior chatlog.ReportBatchReceipt
	if len(saved) > 0 && json.Unmarshal(saved, &prior) != nil {
		return false
	}
	current := in.ReportReceipt()
	return current.Purpose == prior.Purpose && slices.Equal(current.Reports, prior.Reports)
}

type reportDelivery struct {
	Channel   string `json:"channel"`
	Purpose   string `json:"purpose"`
	MessageID string `json:"message_id"`
	State     string `json:"state,omitempty"`
}

type reportDetails struct {
	Observations   []subagent.Observation      `json:"observations,omitempty"`
	ReportID       string                      `json:"report_id"`
	DispatchID     string                      `json:"dispatch_id"`
	ConversationID string                      `json:"conversation_id"`
	SupersededBy   string                      `json:"superseded_by,omitempty"`
	Status         string                      `json:"status"`
	Read           bool                        `json:"read"`
	Received       bool                        `json:"received"`
	Review         string                      `json:"review"`
	Assignment     subagent.Assignment         `json:"assignment"`
	Checks         []subagent.Check            `json:"checks,omitempty"`
	Deliveries     []reportDelivery            `json:"deliveries,omitempty"`
	OutputRef      string                      `json:"output_ref,omitempty"`
	Attachments    []chatlog.MessageAttachment `json:"attachments,omitempty"`
	Unavailable    []string                    `json:"unavailable,omitempty"`
	Error          string                      `json:"error,omitempty"`
}

func reportSnapshot(ctx context.Context, client *ent.Client, owner, key string) (chats.DelegationEvent, error) {
	var ev chats.DelegationEvent
	row, err := client.Message.Query().Where(message.ConversationIDEQ(owner), message.RoleEQ("callback"), message.KeyEQ(key)).
		Select(message.FieldCallback).Only(ctx)
	if err != nil {
		return ev, err
	}
	err = json.Unmarshal([]byte(row.Callback), &ev)
	if err == nil && ev.ReportID != key {
		return ev, chats.ErrStaleReport
	}
	return ev, err
}

func (s *Service) ReadReport(ctx context.Context, j turnstate.Job, key string) (reportDetails, error) {
	var out reportDetails
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		ev, err := reportSnapshot(ctx, tx.Client(), j.Conversation, key)
		if err != nil {
			return err
		}
		d, err := tx.Delegation.Query().Where(delegation.SourceAgentIDEQ(j.Conversation), delegation.IDEQ(ev.DispatchID)).Only(ctx)
		if err != nil {
			return err
		}
		out = reportDetails{ReportID: key, DispatchID: d.ID, ConversationID: d.TargetID, SupersededBy: d.SupersededBy, Status: ev.Status,
			Read: ev.Read, Observations: ev.Observations, OutputRef: ev.OutputRef, Review: ev.Review, Attachments: ev.Attachments}
		out.Error, _ = apperror.Decode(ev.Error)
		out.Assignment, err = chats.DecodeAssignment(d)
		if err != nil {
			return err
		}
		out.Received, err = tx.ResidentEvent.Query().Where(residentevent.KeyEQ(key), residentevent.DeliveredEQ(true)).Exist(ctx)
		if err != nil {
			return err
		}
		for _, file := range ev.Attachments {
			if blob.ChatFileID(file.Path) == "" {
				out.Unavailable = append(out.Unavailable, file.Path)
				continue
			}
			if _, err := s.Blobs.ChatFileContentTx(ctx, tx, j.Account, d.TargetID, file.Path); err != nil {
				out.Unavailable = append(out.Unavailable, file.Path)
			}
		}
		r, err := tx.DelegationReport.Get(ctx, key)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		seq, err := chats.LatestReviewInput(ctx, tx.Client(), j.Conversation)
		if err != nil {
			return err
		}
		out.Review = currentReviewState(r, seq)
		if r.Evidence != "" && out.Review != "pending" {
			var assessment subagent.Review
			if err := json.Unmarshal([]byte(r.Evidence), &assessment); err != nil {
				return err
			}
			out.Checks = assessment.Checks
		}
		if len(r.Deliveries) > 0 {
			if err := json.Unmarshal(r.Deliveries, &out.Deliveries); err != nil {
				return err
			}
			for i, item := range out.Deliveries {
				row, err := tx.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.KeyEQ(item.MessageID)).Only(ctx)
				if err != nil {
					return err
				}
				out.Deliveries[i].State = row.DeliveryState
				out.Deliveries[i].MessageID = chatlog.MessageReference(row)
				out.Deliveries[i].Channel = chatlog.ModelChannelReference(item.Channel)
			}
		}
		return nil
	})
	return out, err
}

type reviewNotice struct {
	ReportID   string `json:"report_id"`
	DispatchID string `json:"dispatch_id"`
	Review     string `json:"review"`
}

func currentReviewState(r *ent.DelegationReport, seq int64) string {
	if r.InputSequence < seq && (r.State == "needs_work" || r.State == "passed" && len(r.Deliveries) == 0) {
		return "pending"
	}
	return r.State
}

func (s *Service) PendingReviews(ctx context.Context, owner string) ([]reviewNotice, error) {
	seq, err := chats.LatestReviewInput(ctx, s.DB.Client, owner)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.DelegationReport.Query().Where(report.HasDispatchWith(delegation.SourceAgentIDEQ(owner),
		delegation.SupersededByEQ("")), report.Or(report.StateIn("pending", "needs_work"),
		report.And(report.StateEQ("passed"), report.InputSequenceLT(seq), report.DeliveriesIsNil()))).Order(report.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]reviewNotice, 0, len(rows))
	for _, row := range rows {
		out = append(out, reviewNotice{row.ID, row.DispatchID, currentReviewState(row, seq)})
	}
	return out, nil
}

func currentReport(ctx context.Context, tx *ent.Tx, owner, key string) (*ent.DelegationReport, subagent.Assignment, error) {
	var a subagent.Assignment
	r, err := tx.DelegationReport.Query().Where(report.IDEQ(key), report.StateNEQ("expired"), report.HasDispatchWith(
		delegation.SourceAgentIDEQ(owner), delegation.SupersededByEQ(""), delegation.StatusNEQ("pending"))).WithDispatch().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, a, chats.ErrStaleReport
	}
	if err != nil {
		return nil, a, err
	}
	d := r.Edges.Dispatch
	a, err = chats.DecodeAssignment(d)
	if err != nil {
		return nil, a, err
	}
	ev, err := reportSnapshot(ctx, tx.Client(), owner, key)
	if err != nil {
		return nil, a, err
	}
	if ev.DispatchID != d.ID || ev.Revision != a.Revision {
		return nil, a, chats.ErrStaleReport
	}
	chat, err := tx.Conversation.Get(ctx, d.TargetID)
	if err != nil && !ent.IsNotFound(err) {
		return nil, a, err
	}
	if chat != nil && a.Revision != 0 && chat.GroupID != a.Project {
		return nil, a, chats.ErrStaleReport
	}
	valid, err := chats.AssignmentSourcesCurrent(ctx, tx.Client(), owner, a)
	if err != nil {
		return nil, a, err
	}
	if !valid {
		return nil, a, chats.ErrStaleReport
	}
	return r, a, nil
}

func (s *Service) ReviewReport(ctx context.Context, j turnstate.Job, call string, in *subagent.Review) (reviewNotice, error) {
	var out reviewNotice
	if in == nil || call == "" || in.ReportID == "" {
		return out, host.ErrInvalid
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.Account); err != nil {
			return err
		}
		if err := s.lockResidentEffect(ctx, tx, j.Account, j.Conversation, j.Turn); err != nil {
			return err
		}
		seq, err := chats.ReviewInputSequence(ctx, tx.Client(), j.Conversation)
		if err != nil {
			return err
		}
		prior, err := tx.DelegationReport.Query().Where(report.ReviewRunEQ(j.Turn), report.ReviewCallEQ(call)).Only(ctx)
		if err == nil {
			if prior.ID != in.ReportID || prior.Evidence != host.PromptJSON(in) {
				return host.ErrInvalid
			}
			if prior.InputSequence != seq || prior.State != in.Verdict {
				return chats.ErrStaleReport
			}
			out = reviewNotice{prior.ID, prior.DispatchID, in.Verdict}
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		r, a, err := currentReport(ctx, tx, j.Conversation, in.ReportID)
		if err != nil {
			return err
		}
		reviewAgain := r.InputSequence < seq && (r.State == "passed" || r.State == "needs_work")
		if r.State != "pending" && !reviewAgain {
			return chats.ErrStaleReport
		}
		delivered, err := tx.ResidentEvent.Query().Where(residentevent.KeyEQ(r.ID), residentevent.DeliveredEQ(true)).Exist(ctx)
		if err != nil {
			return err
		}
		if !delivered {
			return errors.New("review the report after it has been received")
		}
		var observed []subagent.Observation
		if slices.ContainsFunc(in.Checks, func(check subagent.Check) bool { return check.CallID != "" }) {
			ev, err := reportSnapshot(ctx, tx.Client(), j.Conversation, r.ID)
			if err != nil {
				return err
			}
			observed = ev.Observations
			current, err := tx.Run.Get(ctx, j.Turn)
			if err != nil {
				return err
			}
			if len(current.Checkpoint) > 0 {
				state, err := checkpoint.ReadRunCheckpoint(ctx, tx.Client(), j.Conversation, current.Checkpoint)
				if err != nil {
					return err
				}
				history := chats.RecoveryHistory(state.History, j.Turn)
				for index := len(history) - 1; index >= 0; index-- {
					meta := history[index].Metadata
					if meta != nil && (meta.Kind == "user" || meta.Kind == "steering") {
						observed = append(observed, subagent.ObservedChecks(history[index+1:])...)
						break
					}
				}
			}
		}
		if err := in.Validate(a.Acceptance, r.Edges.Dispatch.Status == "completed", observed...); err != nil {
			return err
		}
		out = reviewNotice{r.ID, r.DispatchID, in.Verdict}
		return tx.DelegationReport.UpdateOneID(r.ID).SetState(in.Verdict).SetEvidence(host.PromptJSON(in)).SetReviewRun(j.Turn).
			SetReviewCall(call).SetInputSequence(seq).Exec(ctx)
	})
	return out, err
}

func linkReportDeliveries(ctx context.Context, tx *ent.Tx, owner, key string, in chatlog.SendOutput) error {
	if len(in.ReportIDs) == 0 {
		if in.Purpose != "" {
			return host.ErrInvalid
		}
		return nil
	}
	if in.Purpose == "" {
		in.Purpose = "result"
	}
	if !slices.Contains([]string{"result", "attention"}, in.Purpose) {
		return host.ErrInvalid
	}
	seq, err := chats.ReviewInputSequence(ctx, tx.Client(), owner)
	if err != nil {
		return err
	}
	for _, ref := range in.ReportIDs {
		r, _, err := currentReport(ctx, tx, owner, ref)
		if err != nil {
			return err
		}
		received, err := tx.ResidentEvent.Query().Where(residentevent.KeyEQ(ref), residentevent.DeliveredEQ(true)).Exist(ctx)
		if err != nil {
			return err
		}
		if !received {
			return errors.New("receive the report before delivering it")
		}
		if in.Purpose == "result" && (r.Edges.Dispatch.Status != "completed" || (r.State != "passed" && r.State != "recorded")) {
			return errors.New("review this report before delivering it as a result")
		}
		if r.State == "passed" || r.State == "needs_work" {
			if r.InputSequence != seq {
				return chats.ErrStaleReport
			}
		}
		var sent []reportDelivery
		if len(r.Deliveries) > 0 {
			if err := json.Unmarshal(r.Deliveries, &sent); err != nil {
				return err
			}
		}
		for _, item := range sent {
			if item.Channel == in.Channel && item.Purpose == in.Purpose {
				return errors.New("this report is already linked to a send on this channel; inspect the report receipt")
			}
		}
		sent = append(sent, reportDelivery{Channel: in.Channel, Purpose: in.Purpose, MessageID: key})
		if err := tx.DelegationReport.UpdateOneID(ref).SetDeliveries([]byte(host.PromptJSON(sent))).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Bring unchecked criteria back to the parent in this turn. A user question
// or another action can keep a review open without a repeated reminder.
func (r *Service) RemindReviews(ctx context.Context, j turnstate.Job, state *checkpoint.State) (bool, error) {
	keys, err := r.DB.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.Turn), residentevent.DeliveredEQ(true), residentevent.KindEQ("delegation")).Order(residentevent.ByID()).Select(residentevent.FieldKey).Strings(ctx)
	if err != nil || len(keys) == 0 {
		return false, err
	}
	var pending []string
	// Match the 100-key SQL batches used for resident inputs to fit SQLite bind parameters. All batches contribute to one reminder.
	for batch := range slices.Chunk(keys, 100) {
		ids, err := r.DB.DelegationReport.Query().Where(report.IDIn(batch...), report.StateEQ("pending"), report.DeliveriesIsNil()).Order(report.ByID()).IDs(ctx)
		if err != nil {
			return false, err
		}
		pending = append(pending, ids...)
	}
	if len(pending) == 0 {
		return false, nil
	}
	current := host.PromptJSON(pending)
	if state.ReviewReminder == current {
		return false, nil
	}
	state.ReviewReminder = current
	reminder := model.NewUserMessage(msgcontract.ReviewReminderText + current)
	reminder.Metadata = &model.MessageMetadata{Kind: "review_reminder", TurnID: j.Turn}
	state.Complete = false
	state.AppendPendingInputs(reminder)
	return true, nil
}

// A failed parent can leave a callback consumed with no verdict. Reoffer only
// the outstanding review, once per version. Never replay the delegated task.
func RecoverReviews(ctx context.Context, tx *ent.Tx, j turnstate.Job, status string) error {
	if status != "failed" && status != "interrupted" && status != "stopped" {
		return nil
	}
	events, err := tx.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.Turn), residentevent.DeliveredEQ(true), residentevent.KindIn("delegation", "delegation_review")).All(ctx)
	if err != nil {
		return err
	}
	for _, event := range events {
		key := event.Key
		if event.Kind == "delegation_review" {
			var notice reviewNotice
			if json.Unmarshal([]byte(event.Body), &notice) != nil {
				continue
			}
			key = notice.ReportID
		}
		row, err := tx.DelegationReport.Query().Where(report.IDEQ(key), report.StateIn("pending", "needs_work", "passed"), report.DeliveriesIsNil(),
			report.HasDispatchWith(delegation.SourceAgentIDEQ(j.Conversation), delegation.SupersededByEQ(""))).Only(ctx)
		if ent.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if status == "stopped" {
			if err := tx.DelegationReport.UpdateOneID(key).SetState("expired").Exec(ctx); err != nil {
				return err
			}
			continue
		}
		if event.Kind == "delegation_review" {
			continue
		}
		if err := tx.ResidentEvent.Create().SetAgentID(event.AgentID).SetKey(id.Derive("event", "delegation_review", key)).
			SetKind("delegation_review").SetRunID("").SetBody(host.PromptJSON(reviewNotice{row.ID, row.DispatchID, row.State})).SetCreatedAt(host.Now()).
			OnConflictColumns(residentevent.FieldKey).Ignore().Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func ReadReportOutput(ctx context.Context, client *ent.Client, owner, ref string) (string, error) {
	ev, err := reportSnapshot(ctx, client, owner, strings.TrimPrefix(ref, msgcontract.ReportOutputPrefix))
	if err != nil {
		return "", err
	}
	return ev.Answer, nil
}

// Project terminal callbacks at delivery time so late supersessions are visible.
func (s *Service) DelegationInput(ctx context.Context, tx *ent.Tx, input chatlog.PendingRunInput) (string, error) {
	var ev chats.DelegationEvent
	if json.Unmarshal([]byte(input.Body), &ev) != nil || ev.ReportID == "" {
		return input.Body, nil
	}
	r, err := tx.DelegationReport.Get(ctx, ev.ReportID)
	if ent.IsNotFound(err) {
		return input.Body, nil
	}
	if err != nil {
		return "", err
	}
	ev.Review = r.State
	limit := s.Blobs.Limits().OutputBytes
	if ev.Answer != "" && (len(ev.Answer) > limit || ev.Review == "pending") {
		ev.Conclusion = subagent.ReportConclusion(ev.Answer, limit)
		ev.Answer = ""
	}
	if body := host.PromptJSON(ev); len(body) <= limit {
		return body, nil
	}
	// The report action retrieves all checks and file references. The output
	// reference addresses the original answer, including the omitted prefix.
	ev.Attachments, ev.Unverified, ev.Observations = nil, nil, nil
	ev.Conclusion = subagent.ReportConclusion(ev.Conclusion, limit)
	return host.PromptJSON(ev), nil
}
