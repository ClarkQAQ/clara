package agent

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
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/internal/apperror"
	"clara/internal/blob"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

const reportOutputPrefix = "delegation:"

type reportBatchReceipt struct {
	Purpose string   `json:"purpose"`
	Reports []string `json:"reports"`
}

func (in SendOutput) reportReceipt() reportBatchReceipt {
	if len(in.ReportIDs) > 0 && in.Purpose == "" {
		in.Purpose = "result"
	}
	refs := slices.Clone(in.ReportIDs)
	slices.Sort(refs)
	return reportBatchReceipt{in.Purpose, refs}
}

func matchingReportReceipt(saved json.RawMessage, in SendOutput) bool {
	var prior reportBatchReceipt
	if len(saved) > 0 && json.Unmarshal(saved, &prior) != nil {
		return false
	}
	current := in.reportReceipt()
	return current.Purpose == prior.Purpose && slices.Equal(current.Reports, prior.Reports)
}

type reportDelivery struct {
	Channel   string `json:"channel"`
	Purpose   string `json:"purpose"`
	MessageID string `json:"message_id"`
	State     string `json:"state,omitempty"`
}

type reportDetails struct {
	Observations   []tool.TaskObservation `json:"observations,omitempty"`
	ReportID       string                 `json:"report_id"`
	DispatchID     string                 `json:"dispatch_id"`
	ConversationID string                 `json:"conversation_id"`
	SupersededBy   string                 `json:"superseded_by,omitempty"`
	Status         string                 `json:"status"`
	Read           bool                   `json:"read"`
	Received       bool                   `json:"received"`
	Review         string                 `json:"review"`
	Assignment     tool.Assignment        `json:"assignment"`
	Checks         []tool.TaskCheck       `json:"checks,omitempty"`
	Deliveries     []reportDelivery       `json:"deliveries,omitempty"`
	OutputRef      string                 `json:"output_ref,omitempty"`
	Attachments    []MessageAttachment    `json:"attachments,omitempty"`
	Unavailable    []string               `json:"unavailable,omitempty"`
	Error          string                 `json:"error,omitempty"`
}

func reportSnapshot(ctx context.Context, client *ent.Client, owner, key string) (DelegationEvent, error) {
	var ev DelegationEvent
	row, err := client.Message.Query().Where(message.ConversationIDEQ(owner), message.RoleEQ("callback"), message.KeyEQ(key)).
		Select(message.FieldCallback).Only(ctx)
	if err != nil {
		return ev, err
	}
	err = json.Unmarshal([]byte(row.Callback), &ev)
	if err == nil && ev.ReportID != key {
		return ev, errStaleReport
	}
	return ev, err
}

func (s *Service) readReport(ctx context.Context, j job, key string) (reportDetails, error) {
	var out reportDetails
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		ev, err := reportSnapshot(ctx, tx.Client(), j.conversation, key)
		if err != nil {
			return err
		}
		d, err := tx.Delegation.Query().Where(delegation.SourceAgentIDEQ(j.conversation), delegation.IDEQ(ev.DispatchID)).Only(ctx)
		if err != nil {
			return err
		}
		out = reportDetails{ReportID: key, DispatchID: d.ID, ConversationID: d.TargetID, SupersededBy: d.SupersededBy, Status: ev.Status,
			Read: ev.Read, Observations: ev.Observations, OutputRef: ev.OutputRef, Review: ev.Review, Attachments: ev.Attachments}
		out.Error, _ = apperror.Decode(ev.Error)
		out.Assignment, err = decodeAssignment(d)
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
			if _, err := s.Blobs.ChatFileContentTx(ctx, tx, j.account, d.TargetID, file.Path); err != nil {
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
		seq, err := latestReviewInput(ctx, tx.Client(), j.conversation)
		if err != nil {
			return err
		}
		out.Review = currentReviewState(r, seq)
		if r.Evidence != "" && out.Review != "pending" {
			var assessment tool.TaskReview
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
				row, err := tx.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.KeyEQ(item.MessageID)).Only(ctx)
				if err != nil {
					return err
				}
				out.Deliveries[i].State = row.DeliveryState
				out.Deliveries[i].MessageID = messageReference(row)
				out.Deliveries[i].Channel = modelChannelReference(item.Channel)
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

func (s *Service) pendingReviews(ctx context.Context, owner string) ([]reviewNotice, error) {
	seq, err := latestReviewInput(ctx, s.DB.Client, owner)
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

func currentReport(ctx context.Context, tx *ent.Tx, owner, key string) (*ent.DelegationReport, tool.Assignment, error) {
	var a tool.Assignment
	r, err := tx.DelegationReport.Query().Where(report.IDEQ(key), report.StateNEQ("expired"), report.HasDispatchWith(
		delegation.SourceAgentIDEQ(owner), delegation.SupersededByEQ(""), delegation.StatusNEQ("pending"))).WithDispatch().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, a, errStaleReport
	}
	if err != nil {
		return nil, a, err
	}
	d := r.Edges.Dispatch
	a, err = decodeAssignment(d)
	if err != nil {
		return nil, a, err
	}
	ev, err := reportSnapshot(ctx, tx.Client(), owner, key)
	if err != nil {
		return nil, a, err
	}
	if ev.DispatchID != d.ID || ev.Revision != a.Revision {
		return nil, a, errStaleReport
	}
	chat, err := tx.Conversation.Get(ctx, d.TargetID)
	if err != nil && !ent.IsNotFound(err) {
		return nil, a, err
	}
	if chat != nil && a.Revision != 0 && chat.GroupID != a.Project {
		return nil, a, errStaleReport
	}
	valid, err := assignmentSourcesCurrent(ctx, tx.Client(), owner, a)
	if err != nil {
		return nil, a, err
	}
	if !valid {
		return nil, a, errStaleReport
	}
	return r, a, nil
}

func (s *Service) reviewReport(ctx context.Context, j job, call string, in *tool.TaskReview) (reviewNotice, error) {
	var out reviewNotice
	if in == nil || call == "" || in.ReportID == "" {
		return out, ErrInvalid
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
			return err
		}
		if err := s.Clara.lockResidentEffect(ctx, tx, j.account, j.conversation, j.turn); err != nil {
			return err
		}
		seq, err := reviewInputSequence(ctx, tx.Client(), j.conversation)
		if err != nil {
			return err
		}
		prior, err := tx.DelegationReport.Query().Where(report.ReviewRunEQ(j.turn), report.ReviewCallEQ(call)).Only(ctx)
		if err == nil {
			if prior.ID != in.ReportID || prior.Evidence != promptJSON(in) {
				return ErrInvalid
			}
			if prior.InputSequence != seq || prior.State != in.Verdict {
				return errStaleReport
			}
			out = reviewNotice{prior.ID, prior.DispatchID, in.Verdict}
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		r, a, err := currentReport(ctx, tx, j.conversation, in.ReportID)
		if err != nil {
			return err
		}
		reviewAgain := r.InputSequence < seq && (r.State == "passed" || r.State == "needs_work")
		if r.State != "pending" && !reviewAgain {
			return errStaleReport
		}
		delivered, err := tx.ResidentEvent.Query().Where(residentevent.KeyEQ(r.ID), residentevent.DeliveredEQ(true)).Exist(ctx)
		if err != nil {
			return err
		}
		if !delivered {
			return errors.New("review the report after it has been received")
		}
		var observed []tool.TaskObservation
		if slices.ContainsFunc(in.Checks, func(check tool.TaskCheck) bool { return check.CallID != "" }) {
			ev, err := reportSnapshot(ctx, tx.Client(), j.conversation, r.ID)
			if err != nil {
				return err
			}
			observed = ev.Observations
			current, err := tx.Run.Get(ctx, j.turn)
			if err != nil {
				return err
			}
			if len(current.Checkpoint) > 0 {
				state, err := readRunCheckpoint(ctx, tx.Client(), j.conversation, current.Checkpoint)
				if err != nil {
					return err
				}
				history := recoveryHistory(state.History, j.turn)
				for index := len(history) - 1; index >= 0; index-- {
					meta := history[index].Metadata
					if meta != nil && (meta.Kind == "user" || meta.Kind == "steering") {
						observed = append(observed, tool.ObservedChecks(history[index+1:])...)
						break
					}
				}
			}
		}
		if err := in.Validate(a.Acceptance, r.Edges.Dispatch.Status == "completed", observed...); err != nil {
			return err
		}
		out = reviewNotice{r.ID, r.DispatchID, in.Verdict}
		return tx.DelegationReport.UpdateOneID(r.ID).SetState(in.Verdict).SetEvidence(promptJSON(in)).SetReviewRun(j.turn).
			SetReviewCall(call).SetInputSequence(seq).Exec(ctx)
	})
	return out, err
}

func linkReportDeliveries(ctx context.Context, tx *ent.Tx, owner, key string, in SendOutput) error {
	if len(in.ReportIDs) == 0 {
		if in.Purpose != "" {
			return ErrInvalid
		}
		return nil
	}
	if in.Purpose == "" {
		in.Purpose = "result"
	}
	if !slices.Contains([]string{"result", "attention"}, in.Purpose) {
		return ErrInvalid
	}
	seq, err := reviewInputSequence(ctx, tx.Client(), owner)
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
				return errStaleReport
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
		if err := tx.DelegationReport.UpdateOneID(ref).SetDeliveries([]byte(promptJSON(sent))).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Bring unchecked criteria back to the parent in this turn. A user question
// or another action can keep a review open without a repeated reminder.
func (r *ResidentRuntime) remindReviews(ctx context.Context, j job, state *checkpoint) (bool, error) {
	keys, err := r.service.DB.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.turn), residentevent.DeliveredEQ(true), residentevent.KindEQ("delegation")).Order(residentevent.ByID()).Select(residentevent.FieldKey).Strings(ctx)
	if err != nil || len(keys) == 0 {
		return false, err
	}
	var pending []string
	// Match the 100-key SQL batches used for resident inputs to fit SQLite bind parameters. All batches contribute to one reminder.
	for batch := range slices.Chunk(keys, 100) {
		ids, err := r.service.DB.DelegationReport.Query().Where(report.IDIn(batch...), report.StateEQ("pending"), report.DeliveriesIsNil()).Order(report.ByID()).IDs(ctx)
		if err != nil {
			return false, err
		}
		pending = append(pending, ids...)
	}
	if len(pending) == 0 {
		return false, nil
	}
	current := promptJSON(pending)
	if state.ReviewReminder == current {
		return false, nil
	}
	state.ReviewReminder = current
	reminder := model.NewUserMessage("These reports have unchecked acceptance criteria. Use clara__review__report and clara__review__submit to verify them against the latest user instructions. Mark any missing evidence unverified. For an unresolved decision ask the user and keep the review open. Report IDs: " + current)
	reminder.Metadata = &model.MessageMetadata{Kind: "review_reminder", TurnID: j.turn}
	state.Complete = false
	state.appendPendingInputs(reminder)
	return true, nil
}

// A failed parent can leave a callback consumed with no verdict. Reoffer only
// the outstanding review, once per version. Never replay the delegated task.
func recoverReviews(ctx context.Context, tx *ent.Tx, j job, status string) error {
	if status != "failed" && status != "interrupted" && status != "stopped" {
		return nil
	}
	events, err := tx.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.turn), residentevent.DeliveredEQ(true), residentevent.KindIn("delegation", "delegation_review")).All(ctx)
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
			report.HasDispatchWith(delegation.SourceAgentIDEQ(j.conversation), delegation.SupersededByEQ(""))).Only(ctx)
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
			SetKind("delegation_review").SetRunID("").SetBody(promptJSON(reviewNotice{row.ID, row.DispatchID, row.State})).SetCreatedAt(now()).
			OnConflictColumns(residentevent.FieldKey).Ignore().Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func clearDelegationReviews(ctx context.Context, tx *ent.Tx, owner string) error {
	if _, err := tx.DelegationReport.Delete().Where(report.HasDispatchWith(delegation.SourceAgentIDEQ(owner))).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Delegation.Update().Where(delegation.SourceAgentIDEQ(owner), delegation.StatusNEQ("pending")).ClearAssignment().Exec(ctx); err != nil {
		return err
	}
	return tx.ResidentEvent.Update().Where(residentevent.HasAgentWith(residentagent.ConversationIDEQ(owner)),
		residentevent.KindIn("delegation", "delegation_review"), residentevent.DeliveredEQ(true)).SetBody("").Exec(ctx)
}

func readReportOutput(ctx context.Context, client *ent.Client, owner, ref string) (string, error) {
	ev, err := reportSnapshot(ctx, client, owner, strings.TrimPrefix(ref, reportOutputPrefix))
	if err != nil {
		return "", err
	}
	return ev.Answer, nil
}

// Project terminal callbacks at delivery time so late supersessions are visible.
func (s *Service) delegationInput(ctx context.Context, tx *ent.Tx, input pendingRunInput) (string, error) {
	var ev DelegationEvent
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
		ev.Conclusion = tool.ReportConclusion(ev.Answer, limit)
		ev.Answer = ""
	}
	if body := promptJSON(ev); len(body) <= limit {
		return body, nil
	}
	// The report action retrieves all checks and file references. The output
	// reference addresses the original answer, including the omitted prefix.
	ev.Attachments, ev.Unverified, ev.Observations = nil, nil, nil
	ev.Conclusion = tool.ReportConclusion(ev.Conclusion, limit)
	return promptJSON(ev), nil
}
