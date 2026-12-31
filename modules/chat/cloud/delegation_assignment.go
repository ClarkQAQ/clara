package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/delegation"
	report "clara/ent/cloud/delegationreport"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/tool/subagent"
)

var ErrStaleReport = errors.New("this assignment or report changed; read its current version and reconcile new instructions")

var ErrPendingInstructions = errors.New("new user input is waiting; reconcile it before reviewing or delivering this result")

type AssignmentRequest struct {
	Sources            []subagent.DecisionSource
	Acceptance         []string
	Supersedes, Rework string
}

func (a AssignmentRequest) empty() bool {
	return len(a.Sources) == 0 && len(a.Acceptance) == 0 && a.Supersedes == "" && a.Rework == ""
}

func ConversationSource(client *ent.Client, owner string) subagent.SourceResolver {
	return func(ctx context.Context, ref subagent.DecisionSource) (subagent.DecisionQuote, error) {
		row, err := client.Message.Query().Where(message.ConversationIDEQ(owner), chatlog.MessageReferenceFilter(ref.Message),
			message.RoleIn("user", "channel", "assistant"), message.SendKeyEQ("")).Only(ctx)
		if err != nil {
			return subagent.DecisionQuote{}, err
		}
		ref.Message = row.Key
		return subagent.DecisionQuote{DecisionSource: ref, Owner: owner, Role: row.Role, Text: chatlog.VisibleMessageText(row)}, nil
	}
}

func DecodeAssignment(row *ent.Delegation) (subagent.Assignment, error) {
	var a subagent.Assignment
	if len(row.Assignment) == 0 {
		return a, nil
	}
	err := json.Unmarshal(row.Assignment, &a)
	return a, err
}

// The sender and the recipient are protected by the account write lock.
func (s *Service) saveAssignment(ctx context.Context, tx *ent.Tx, d *DispatchSource, target *ent.Conversation, goal string, create *ent.DelegationCreate) error {
	req := d.Request
	quotes, err := subagent.ResolveSources(ctx, req.Sources, ConversationSource(tx.Client(), d.Agent))
	if err != nil {
		return err
	}
	a := subagent.Assignment{Goal: goal, Sources: quotes, Project: target.GroupID, Acceptance: req.Acceptance, Supersedes: req.Supersedes, Revision: 1}
	for _, item := range a.Acceptance {
		if strings.TrimSpace(item) == "" {
			return host.ErrInvalid
		}
	}
	if req.Rework != "" && req.Supersedes == "" {
		return host.ErrInvalid
	}
	if req.Supersedes != "" {
		prev, err := tx.Delegation.Query().Where(delegation.IDEQ(req.Supersedes), delegation.TargetIDEQ(target.ID),
			delegation.SourceAgentIDEQ(d.Agent), delegation.SupersededByEQ("")).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrStaleReport
		}
		if err != nil {
			return err
		}
		old, err := DecodeAssignment(prev)
		if err != nil {
			return err
		}
		if old.Revision > 0 && old.Project != target.GroupID {
			return ErrStaleReport
		}
		a.Revision = max(old.Revision, 1) + 1
		if len(a.Acceptance) == 0 {
			a.Acceptance = old.Acceptance
		}
		a.Sources = append(old.Sources, quotes...)
		if req.Rework != "" {
			current, err := tx.DelegationReport.Query().Where(report.IDEQ(req.Rework), report.DispatchIDEQ(prev.ID), report.StateEQ("needs_work")).Only(ctx)
			if ent.IsNotFound(err) {
				return ErrStaleReport
			}
			if err != nil {
				return err
			}
			seq, err := ReviewInputSequence(ctx, tx.Client(), d.Agent)
			if err != nil {
				return err
			}
			if current.InputSequence != seq {
				return ErrStaleReport
			}
		}
		n, err := tx.Delegation.Update().Where(delegation.IDEQ(prev.ID), delegation.SupersededByEQ("")).SetSupersededBy(d.ID()).Save(ctx)
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrStaleReport
		}
		if err := expireReports(ctx, tx, []string{prev.ID}); err != nil {
			return err
		}
		if prev.Status == "pending" {
			// A queued, unread revision must never run independently after replacement.
			unread, err := tx.TurnInput.Delete().Where(turninput.TurnIDEQ(prev.TurnID), turninput.DeliveredEQ(false),
				turninput.HasMessageWith(message.KeyEQ(prev.MessageID))).Exec(ctx)
			if err != nil {
				return err
			}
			d.replacedUnread = unread > 0
			if prev.TurnID == "" || unread > 0 {
				if err := tx.Submission.Update().Where(submission.KeyEQ(prev.MessageID)).SetStatus(submission.StatusQueued).Exec(ctx); err != nil {
					return err
				}
				if err := RemoveSubmissions(ctx, tx, target.ID, prev.MessageID); err != nil {
					return err
				}
				event := DelegationEvent{DispatchID: prev.ID, ConversationID: target.ID, Title: target.Title, TurnID: prev.TurnID, MessageID: prev.MessageID, Status: "canceled", Error: host.StoredStatus("delegation_superseded", "A newer assignment replaced this unread input.")}
				if err := finishDelegation(ctx, s.DB, tx, d.Agent, event, 0); err != nil {
					return err
				}
			}
		}
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return create.SetAssignment(raw).Exec(ctx)
}

func AssignmentSourcesCurrent(ctx context.Context, client *ent.Client, owner string, a subagent.Assignment) (bool, error) {
	source := ConversationSource(client, owner)
	for _, q := range a.Sources {
		live, err := source(ctx, q.DecisionSource)
		if ent.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if live != q {
			return false, nil
		}
	}
	return true, nil
}

func expireReports(ctx context.Context, tx *ent.Tx, ids []string) error {
	return tx.DelegationReport.Update().Where(report.DispatchIDIn(ids...), report.StateNEQ("expired")).SetState("expired").Exec(ctx)
}

func ReviewInputSequence(ctx context.Context, client *ent.Client, owner string) (int64, error) {
	inputs := client.ResidentEvent.Query().Where(residentevent.HasAgentWith(residentagent.ConversationIDEQ(owner)), residentevent.KindIn("user", "channel"))
	pending, err := inputs.Clone().Where(residentevent.DeliveredEQ(false)).Exist(ctx)
	if err != nil {
		return 0, err
	}
	if pending {
		return 0, ErrPendingInstructions
	}
	return LatestReviewInput(ctx, client, owner)
}

func LatestReviewInput(ctx context.Context, client *ent.Client, owner string) (int64, error) {
	seq, err := client.ResidentEvent.Query().Where(residentevent.HasAgentWith(residentagent.ConversationIDEQ(owner)),
		residentevent.KindIn("user", "channel"), residentevent.DeliveredEQ(true)).Order(ent.Desc(residentevent.FieldID)).FirstID(ctx)
	return seq, ent.MaskNotFound(err)
}

func (s *Service) AssignmentInput(ctx context.Context, tx *ent.Tx, j turnstate.Job, row chatlog.PendingRunInput) (string, error) {
	dispatch, err := tx.Delegation.Query().Where(delegation.TargetIDEQ(j.Conversation), delegation.MessageIDEQ(row.MessageKey),
		delegation.AssignmentNotNil()).Only(ctx)
	if ent.IsNotFound(err) {
		return row.Body, nil
	}
	if err != nil {
		return "", err
	}
	a, err := DecodeAssignment(dispatch)
	if err != nil {
		return "", err
	}
	chat, err := tx.Conversation.Get(ctx, j.Conversation)
	if err != nil {
		return "", err
	}
	valid, err := AssignmentSourcesCurrent(ctx, tx.Client(), dispatch.SourceAgentID, a)
	if err != nil {
		return "", err
	}
	if !valid || chat.GroupID != a.Project || dispatch.SupersededBy != "" {
		return "This assignment, its sources or its project changed. Do not act on it. Report the changed scope.", nil
	}
	a.Goal = row.Body
	return s.Activity.AttachmentDetails(ctx, tx, j.Conversation, "Complete assignment including source messages and acceptance criteria", a.Prompt())
}
