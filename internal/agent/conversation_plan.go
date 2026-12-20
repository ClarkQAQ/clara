package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"clara/internal/db/ent"
	conv "clara/internal/db/ent/conversation"
	"clara/internal/db/ent/conversationplan"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const (
	planPending   = "pending"
	planRunning   = "running"
	planPaused    = "paused"
	planBlocked   = "blocked"
	planCompleted = "completed"
	planDiscarded = "discarded"
)

func ReadConversationPlans(ctx context.Context, client *ent.Client, chat *ent.Conversation) (approved, pending *ent.ConversationPlan, err error) {
	if chat.Kind != conv.KindOrdinary {
		return nil, nil, nil
	}
	plans := client.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID))
	approved, err = plans.Clone().Where(conversationplan.StateNEQ(planPending), conversationplan.TurnIDNEQ("")).
		Order(ent.Desc(conversationplan.FieldTurnID)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, nil, err
	}
	pending, err = pendingConversationPlan(ctx, client, chat)
	return approved, pending, err
}

func planForDirectMessage(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) (string, error) {
	if chat.Kind != conv.KindOrdinary || chat.PlanMode {
		return "", nil
	}
	key, err := tx.Conversation.Query().Where(conv.IDEQ(chat.ID),
		conv.Not(conv.HasPlansWith(conversationplan.StateEQ(planPending)))).
		QueryPlans().Where(conversationplan.StateIn(planPaused, planBlocked)).OnlyID(ctx)
	return key, ent.MaskNotFound(err)
}

func pendingConversationPlan(ctx context.Context, client *ent.Client, chat *ent.Conversation) (*ent.ConversationPlan, error) {
	if chat.Kind != conv.KindOrdinary {
		return nil, nil
	}
	pending, err := client.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID),
		conversationplan.StateEQ(planPending)).Only(ctx)
	if ent.IsNotFound(err) {
		return legacyPendingPlan(ctx, client, chat)
	}
	return pending, err
}

func legacyPendingPlan(ctx context.Context, client *ent.Client, chat *ent.Conversation) (*ent.ConversationPlan, error) {
	if !chat.PlanMode {
		return nil, nil
	}
	latest, err := client.Message.Query().Where(message.ConversationIDEQ(chat.ID)).
		Order(ent.Desc(message.FieldID)).First(ctx)
	if err != nil {
		return nil, ent.MaskNotFound(err)
	}
	if latest.Role != "assistant" {
		return nil, nil
	}
	proposal, ok := ParseProposal(latest.Body)
	if !ok {
		return nil, nil
	}
	valid, err := client.Run.Query().Where(run.IDEQ(latest.TurnID), run.ConversationIDEQ(chat.ID),
		run.KindEQ(run.KindOrdinary), run.StateEQ(run.StateCompleted), run.PlanModeEQ(true)).Exist(ctx)
	if err != nil || !valid {
		return nil, err
	}
	known, err := client.ConversationPlan.Query().Where(conversationplan.IDEQ(latest.Key)).Exist(ctx)
	if err != nil || known {
		return nil, err
	}
	return &ent.ConversationPlan{ID: latest.Key, ConversationID: chat.ID, Markdown: proposal.Markdown, State: planPending, CreatedAt: latest.CreatedAt}, nil
}

func planChanged(ctx context.Context, store *entstore.Store, tx *ent.Tx, conversation, turn string) error {
	return insertEvent(ctx, store, tx, conversation, turn, "plan.changed", "")
}

func discardPendingPlans(ctx context.Context, tx *ent.Tx, conversation string) (int, error) {
	return tx.ConversationPlan.Update().Where(conversationplan.ConversationIDEQ(conversation), conversationplan.StateEQ(planPending)).
		SetState(planDiscarded).Save(ctx)
}

func persistProposal(ctx context.Context, store *entstore.Store, tx *ent.Tx, reply *ent.Message, markdown string) (*ent.ConversationPlan, error) {
	plan, err := tx.ConversationPlan.Create().SetID(reply.Key).SetConversationID(reply.ConversationID).
		SetMarkdown(markdown).SetState(planPending).SetCreatedAt(now()).Save(ctx)
	if err != nil {
		return nil, err
	}
	return plan, planChanged(ctx, store, tx, reply.ConversationID, reply.TurnID)
}

func (s *Service) proposeReply(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key string) (*ent.ConversationPlan, error) {
	if err := ensureIdle(ctx, tx, chat.ID); err != nil {
		return nil, err
	}
	latest, err := tx.Message.Query().Where(message.ConversationIDEQ(chat.ID)).Order(ent.Desc(message.FieldID)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	if latest == nil || latest.Key != key || latest.Role != "assistant" || len(latest.Attachment) != 0 ||
		latest.PlanProposal || strings.TrimSpace(latest.Body) == "" {
		return nil, ErrStalePlan
	}
	if _, tagged := ParseProposal(latest.Body); tagged {
		return nil, ErrStalePlan
	}
	current, err := latestOrdinaryRecoveryRun(ctx, tx.Client(), chat.ID)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	if current == nil || current.ID != latest.TurnID || current.State != run.StateCompleted ||
		current.PlanMode == nil || !*current.PlanMode {
		return nil, ErrStalePlan
	}
	pending, err := tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID),
		conversationplan.StateEQ(planPending)).Exist(ctx)
	if err != nil {
		return nil, err
	}
	if pending {
		return nil, ErrStalePlan
	}
	if err := tx.Message.UpdateOne(latest).SetPlanProposal(true).Exec(ctx); err != nil {
		return nil, err
	}
	return persistProposal(ctx, s.DB, tx, latest, latest.Body)
}

func approvalInput(ctx context.Context, client *ent.Client, j job, key string) (string, error) {
	if j.planID == key {
		// The approved_plan context supplies the full Markdown for tracked runs.
		return approvalCommand, nil
	}
	// Approvals queued before plan tracking only reference the original tagged reply.
	reply, err := replyMessage(ctx, client, j.conversation, key)
	if err != nil {
		return "", err
	}
	proposal, ok := ParseProposal(reply.Body)
	if !ok {
		return "", ErrInvalid
	}
	return approvedPlanInstruction + proposal.Markdown, nil
}

func bindPlanRun(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key, turn string) error {
	row, err := tx.ConversationPlan.Query().Where(conversationplan.IDEQ(key), conversationplan.ConversationIDEQ(chat.ID),
		conversationplan.StateIn(planPending, planPaused, planBlocked)).Only(ctx)
	if ent.IsNotFound(err) {
		return ErrStalePlan
	}
	if err != nil {
		return err
	}
	if row.State == planPending && chat.PlanMode {
		settings, err := readPlanModeSettings(ctx, tx.Client(), chat.AccountID)
		if err != nil {
			return err
		}
		if settings.DisablePlanModeOnApproval {
			if err := tx.Conversation.UpdateOneID(chat.ID).SetPlanMode(false).Exec(ctx); err != nil {
				return err
			}
			entstore.MarkChangeAfterCommit(ctx, tx)
		}
	}
	active := tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID),
		conversationplan.StateIn(planRunning, planPaused, planBlocked))
	prior, err := active.Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if prior != nil && prior.ID != key {
		if err := tx.ConversationPlan.UpdateOneID(prior.ID).SetState(planDiscarded).Exec(ctx); err != nil {
			return err
		}
	}
	return tx.ConversationPlan.UpdateOneID(row.ID).SetTurnID(turn).SetState(planRunning).SetSummary("").Exec(ctx)
}

func finishPlanRun(ctx context.Context, store *entstore.Store, tx *ent.Tx, current *ent.Run, state *checkpoint, status string) error {
	if current.PlanID == "" {
		return nil
	}
	outcome := planPaused
	summary := ""
	if status == string(run.StateCompleted) && (state.PlanOutcome == planCompleted || state.PlanOutcome == planBlocked) {
		outcome, summary = state.PlanOutcome, state.PlanSummary
	}
	changed, err := tx.ConversationPlan.Update().Where(conversationplan.IDEQ(current.PlanID),
		conversationplan.TurnIDEQ(current.ID), conversationplan.StateEQ(planRunning)).
		SetState(outcome).SetSummary(summary).Save(ctx)
	if err != nil || changed == 0 {
		return err
	}
	return planChanged(ctx, store, tx, current.ConversationID, current.ID)
}

func (s *Service) ControlPlan(ctx context.Context, account, conversation, key, action string) (*ent.ConversationPlan, string, error) {
	if key == "" || (action != "propose" && action != "resume" && action != "discard") {
		return nil, "", ErrInvalid
	}
	var result *ent.ConversationPlan
	var turn string
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		chat, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if chat.Kind != conv.KindOrdinary {
			return ErrNotOrdinary
		}
		if chat.Archived {
			return ErrArchived
		}
		if action == "propose" && !chat.PlanMode {
			return ErrStalePlan
		}
		row, err := tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(conversation),
			conversationplan.IDEQ(key)).Only(ctx)
		if ent.IsNotFound(err) && action == "propose" {
			result, err = s.proposeReply(ctx, tx, chat, key)
			return err
		}
		if ent.IsNotFound(err) && action == "discard" {
			row, err = legacyPendingPlan(ctx, tx.Client(), chat)
			if err == nil && row != nil && row.ID == key {
				result, err = tx.ConversationPlan.Create().SetID(key).SetConversationID(conversation).SetMarkdown(row.Markdown).
					SetState(planDiscarded).SetCreatedAt(row.CreatedAt).Save(ctx)
				if err != nil {
					return err
				}
				return planChanged(ctx, s.DB, tx, conversation, "")
			}
		}
		if err != nil || row == nil {
			if ent.IsNotFound(err) || err == nil {
				return ErrStalePlan
			}
			return err
		}
		if action == "propose" {
			if row.State != planPending {
				return ErrStalePlan
			}
			result = row
			return nil
		}
		if action == "resume" && row.State == planRunning || action == "discard" && row.State == planDiscarded {
			result, turn = row, row.TurnID
			return nil
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		switch action {
		case "discard":
			if row.State != planPending && row.State != planPaused && row.State != planBlocked {
				return ErrStalePlan
			}
			result, err = tx.ConversationPlan.UpdateOneID(key).SetState(planDiscarded).Save(ctx)
		case "resume":
			if row.State != planPaused && row.State != planBlocked {
				return ErrStalePlan
			}
			pending, readErr := pendingConversationPlan(ctx, tx.Client(), chat)
			if readErr != nil {
				return readErr
			}
			if pending != nil {
				return ErrStalePlan
			}
			if err := s.canSubmit(ctx, tx, chat); err != nil {
				return err
			}
			if chat.Paused {
				return ErrBusy
			}
			if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
				count, err := activeRunCount(ctx, tx.Client(), account)
				if err != nil {
					return err
				}
				if count >= limit {
					return ErrBusy
				}
			}
			alias, effort := chat.ModelAlias, chat.ReasoningEffort
			if s.SelectModel != nil {
				alias, err = s.SelectModel(ctx, tx, chat.AccountID, alias, effort)
				if err != nil {
					return err
				}
			}
			turn = id.New("turn")
			if _, err := createQueuedRun(ctx, tx, chat, turn, alias, effort, false, key); err != nil {
				return err
			}
			result, err = tx.ConversationPlan.Get(ctx, key)
			if err == nil && chat.QueuePaused {
				if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(false).Exec(ctx); err != nil {
					return err
				}
				if err := queueChanged(ctx, s.DB, tx, conversation); err != nil {
					return err
				}
			}
		}
		if err != nil {
			return err
		}
		return planChanged(ctx, s.DB, tx, conversation, turn)
	})
	if err == nil {
		s.signal()
	}
	return result, turn, err
}

func (s *Service) updateTrackedPlan(ctx context.Context, j job, state *checkpoint, update tool.PlanUpdate) error {
	next := *state
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.conversation); err != nil {
			return err
		}
		row, err := tx.ConversationPlan.Query().Where(conversationplan.IDEQ(j.planID),
			conversationplan.TurnIDEQ(j.turn), conversationplan.StateEQ(planRunning)).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrStalePlan
		}
		if err != nil {
			return err
		}
		var current tool.PlanState
		if len(row.Checklist) > 0 {
			if err := json.Unmarshal(row.Checklist, &current); err != nil {
				return err
			}
		}
		plan, err := tool.ValidatePlanUpdate(current, update)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		if err := tx.ConversationPlan.UpdateOneID(row.ID).SetChecklist(raw).Exec(ctx); err != nil {
			return err
		}
		next.PlanOutcome, next.PlanSummary = update.Status, strings.TrimSpace(update.Summary)
		if err := writeCheckpoint(ctx, s.DB, tx, j, &next); err != nil {
			return err
		}
		return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "plan", string(raw))
	})
	if err == nil {
		*state = next
	}
	return err
}

func (s *Service) continueTrackedPlan(ctx context.Context, j job, state *checkpoint) error {
	next := *state
	next.Complete, next.Final = false, ""
	next.History = slices.Clone(state.History)
	next.appendPlanContinuation(j.turn)
	if err := s.save(ctx, j, &next); err != nil {
		return err
	}
	*state = next
	return nil
}

func (state *checkpoint) appendPlanContinuation(turn string) {
	continuation := model.NewUserMessage("Continue executing the approved plan. Make concrete progress on the remaining steps. Use update_plan to report verified completion or a concrete blocker.")
	continuation.Metadata = &model.MessageMetadata{Kind: model.MessageKindInternalTurn, TurnID: turn}
	state.appendPendingInputs(continuation)
}
