package conversation

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationplan"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/agent/checkpoint"
	runevents "clara/internal/agent/events"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	turnstate "clara/internal/agent/turn"
	store "clara/internal/store/cloud"
	plantool "clara/pkg/tool/plan"
	"clara/pkg/util/id"
)

func ReadPlans(ctx context.Context, client *ent.Client, chat *ent.Conversation) (approved, pending *ent.ConversationPlan, err error) {
	if chat.Kind != conv.KindOrdinary {
		return nil, nil, nil
	}
	plans := client.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID))
	approved, err = plans.Clone().Where(conversationplan.StateNEQ(checkpoint.PlanPending), conversationplan.TurnIDNEQ("")).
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
		conv.Not(conv.HasPlansWith(conversationplan.StateEQ(checkpoint.PlanPending)))).
		QueryPlans().Where(conversationplan.StateIn(checkpoint.PlanPaused, checkpoint.PlanBlocked)).OnlyID(ctx)
	return key, ent.MaskNotFound(err)
}

func pendingConversationPlan(ctx context.Context, client *ent.Client, chat *ent.Conversation) (*ent.ConversationPlan, error) {
	if chat.Kind != conv.KindOrdinary {
		return nil, nil
	}
	pending, err := client.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID),
		conversationplan.StateEQ(checkpoint.PlanPending)).Only(ctx)
	return pending, ent.MaskNotFound(err)
}

func PlanChanged(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn string) error {
	return runevents.InsertEvent(ctx, db, tx, conversation, turn, "plan.changed", "")
}

func DiscardPendingPlans(ctx context.Context, tx *ent.Tx, conversation string) (int, error) {
	return tx.ConversationPlan.Update().Where(conversationplan.ConversationIDEQ(conversation), conversationplan.StateEQ(checkpoint.PlanPending)).
		SetState(checkpoint.PlanDiscarded).Save(ctx)
}

func PersistProposal(ctx context.Context, db *store.Store, tx *ent.Tx, reply *ent.Message, markdown string) (*ent.ConversationPlan, error) {
	plan, err := tx.ConversationPlan.Create().SetID(reply.Key).SetConversationID(reply.ConversationID).
		SetMarkdown(markdown).SetState(checkpoint.PlanPending).SetCreatedAt(host.Now()).Save(ctx)
	if err != nil {
		return nil, err
	}
	if err := notifyQueuedPlan(ctx, db, tx, reply, plan); err != nil {
		return nil, err
	}
	return plan, PlanChanged(ctx, db, tx, reply.ConversationID, reply.TurnID)
}

func (s *Service) proposeReply(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key string) (*ent.ConversationPlan, error) {
	if err := runevents.EnsureIdle(ctx, tx, chat.ID); err != nil {
		return nil, err
	}
	latest, err := tx.Message.Query().Where(message.ConversationIDEQ(chat.ID)).Order(ent.Desc(message.FieldID)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	if latest == nil || latest.Key != key || latest.Role != "assistant" || len(latest.Attachment) != 0 ||
		latest.PlanProposal || strings.TrimSpace(latest.Body) == "" {
		return nil, host.ErrStalePlan
	}
	if _, tagged := ParseProposal(latest.Body); tagged {
		return nil, host.ErrStalePlan
	}
	current, err := latestOrdinaryRecoveryRun(ctx, tx.Client(), chat.ID)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	if current == nil || current.ID != latest.TurnID || current.State != run.StateCompleted ||
		current.PlanMode == nil || !*current.PlanMode {
		return nil, host.ErrStalePlan
	}
	pending, err := tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID),
		conversationplan.StateEQ(checkpoint.PlanPending)).Exist(ctx)
	if err != nil {
		return nil, err
	}
	if pending {
		return nil, host.ErrStalePlan
	}
	if err := tx.Message.UpdateOne(latest).SetPlanProposal(true).Exec(ctx); err != nil {
		return nil, err
	}
	return PersistProposal(ctx, s.DB, tx, latest, latest.Body)
}

func ApprovalInput(ctx context.Context, client *ent.Client, j turnstate.Job, key string) (string, error) {
	if j.PlanID == key {
		// The approved_plan context supplies the full Markdown for tracked runs.
		return chatlog.ApprovalCommand, nil
	}
	// Approvals queued before plan tracking only reference the original tagged reply.
	reply, err := chatlog.ReplyMessage(ctx, client, j.Conversation, key)
	if err != nil {
		return "", err
	}
	proposal, ok := ParseProposal(reply.Body)
	if !ok {
		return "", host.ErrInvalid
	}
	return chatlog.ApprovedPlanInstruction + proposal.Markdown, nil
}

func bindPlanRun(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key, turn string) error {
	row, err := tx.ConversationPlan.Query().Where(conversationplan.IDEQ(key), conversationplan.ConversationIDEQ(chat.ID),
		conversationplan.StateIn(checkpoint.PlanPending, checkpoint.PlanPaused, checkpoint.PlanBlocked)).Only(ctx)
	if ent.IsNotFound(err) {
		return host.ErrStalePlan
	}
	if err != nil {
		return err
	}
	if row.State == checkpoint.PlanPending && chat.PlanMode {
		settings, err := runevents.ReadComposerSettings(ctx, tx.Client(), chat.AccountID)
		if err != nil {
			return err
		}
		if settings.DisablePlanModeOnApproval {
			if err := tx.Conversation.UpdateOneID(chat.ID).SetPlanMode(false).Exec(ctx); err != nil {
				return err
			}
			store.MarkChangeAfterCommit(ctx, tx)
		}
	}
	active := tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID),
		conversationplan.StateIn(checkpoint.PlanRunning, checkpoint.PlanPaused, checkpoint.PlanBlocked))
	prior, err := active.Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if prior != nil && prior.ID != key {
		if err := tx.ConversationPlan.UpdateOneID(prior.ID).SetState(checkpoint.PlanDiscarded).Exec(ctx); err != nil {
			return err
		}
	}
	update := tx.ConversationPlan.UpdateOneID(row.ID).SetTurnID(turn).SetState(checkpoint.PlanRunning).SetSummary("").SetRunningSince(0)
	if row.DurationMs == nil {
		update.SetDurationMs(0)
	}
	return update.Exec(ctx)
}

// Dispatch starts a fresh interval even after a crash. Only the accumulated
// duration at the last committed checkpoint survives a worker restart.
func StartPlanClock(ctx context.Context, tx *ent.Tx, current *ent.Run) error {
	if current.PlanID == "" {
		return nil
	}
	return tx.ConversationPlan.Update().Where(conversationplan.IDEQ(current.PlanID),
		conversationplan.TurnIDEQ(current.ID), conversationplan.StateEQ(checkpoint.PlanRunning)).
		SetRunningSince(host.Now()).Exec(ctx)
}

func FinishPlanRun(ctx context.Context, db *store.Store, tx *ent.Tx, current *ent.Run, state *checkpoint.State, status string) error {
	if current.PlanID == "" {
		return nil
	}
	outcome := checkpoint.PlanPaused
	summary := ""
	if status == string(run.StateCompleted) && (state.PlanOutcome == checkpoint.PlanCompleted || state.PlanOutcome == checkpoint.PlanBlocked) {
		outcome, summary = state.PlanOutcome, state.PlanSummary
	}
	changed, err := tx.ConversationPlan.Update().Where(conversationplan.IDEQ(current.PlanID),
		conversationplan.TurnIDEQ(current.ID), conversationplan.StateEQ(checkpoint.PlanRunning)).
		SetState(outcome).SetSummary(summary).SetRunningSince(0).Save(ctx)
	if err != nil || changed == 0 {
		return err
	}
	return PlanChanged(ctx, db, tx, current.ConversationID, current.ID)
}

func (s *Service) ControlPlan(ctx context.Context, account, conversation, key, action string) (*ent.ConversationPlan, string, error) {
	if key == "" || (action != "propose" && action != "resume" && action != "discard") {
		return nil, "", host.ErrInvalid
	}
	var result *ent.ConversationPlan
	var turn string
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		chat, err := runevents.MutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if chat.Kind != conv.KindOrdinary {
			return host.ErrNotOrdinary
		}
		if chat.Archived {
			return host.ErrArchived
		}
		if action == "propose" && !chat.PlanMode {
			return host.ErrStalePlan
		}
		row, err := tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(conversation),
			conversationplan.IDEQ(key)).Only(ctx)
		if ent.IsNotFound(err) && action == "propose" {
			result, err = s.proposeReply(ctx, tx, chat, key)
			return err
		}
		if ent.IsNotFound(err) {
			return host.ErrStalePlan
		}
		if err != nil {
			return err
		}
		if action == "propose" {
			if row.State != checkpoint.PlanPending {
				return host.ErrStalePlan
			}
			result = row
			return nil
		}
		if action == "resume" && row.State == checkpoint.PlanRunning || action == "discard" && row.State == checkpoint.PlanDiscarded {
			result, turn = row, row.TurnID
			return nil
		}
		if err := runevents.EnsureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		switch action {
		case "discard":
			if row.State != checkpoint.PlanPending && row.State != checkpoint.PlanPaused && row.State != checkpoint.PlanBlocked {
				return host.ErrStalePlan
			}
			result, err = tx.ConversationPlan.UpdateOneID(key).SetState(checkpoint.PlanDiscarded).Save(ctx)
		case "resume":
			if row.State != checkpoint.PlanPaused && row.State != checkpoint.PlanBlocked {
				return host.ErrStalePlan
			}
			pending, readErr := pendingConversationPlan(ctx, tx.Client(), chat)
			if readErr != nil {
				return readErr
			}
			if pending != nil {
				return host.ErrStalePlan
			}
			if err := s.canSubmit(ctx, tx, chat); err != nil {
				return err
			}
			if chat.Paused {
				return host.ErrBusy
			}
			if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
				count, err := runevents.ActiveRunCount(ctx, tx.Client(), account)
				if err != nil {
					return err
				}
				if count >= limit {
					return host.ErrBusy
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
			if _, err := s.createQueuedRun(ctx, tx, chat, turn, alias, effort, false, key); err != nil {
				return err
			}
			result, err = tx.ConversationPlan.Get(ctx, key)
			if err == nil && chat.QueuePaused {
				if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(false).Exec(ctx); err != nil {
					return err
				}
				if err := runevents.QueueChanged(ctx, s.DB, tx, conversation); err != nil {
					return err
				}
			}
		}
		if err != nil {
			return err
		}
		store.MarkChangeAfterCommit(ctx, tx)
		return PlanChanged(ctx, s.DB, tx, conversation, turn)
	})
	if err == nil {
		s.Signal()
	}
	return result, turn, err
}

func (s *Service) UpdateTrackedPlan(ctx context.Context, j turnstate.Job, state *checkpoint.State, update plantool.Update) error {
	next := *state
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.Conversation); err != nil {
			return err
		}
		row, err := tx.ConversationPlan.Query().Where(conversationplan.IDEQ(j.PlanID),
			conversationplan.TurnIDEQ(j.Turn), conversationplan.StateEQ(checkpoint.PlanRunning)).Only(ctx)
		if ent.IsNotFound(err) {
			return host.ErrStalePlan
		}
		if err != nil {
			return err
		}
		var current plantool.State
		if len(row.Checklist) > 0 {
			if err := json.Unmarshal(row.Checklist, &current); err != nil {
				return err
			}
		}
		plan, err := plantool.Validate(current, update)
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
		if err := checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, &next); err != nil {
			return err
		}
		return runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "plan", string(raw))
	})
	if err == nil {
		*state = next
	}
	return err
}

func (s *Service) ContinueTrackedPlan(ctx context.Context, j turnstate.Job, state *checkpoint.State) error {
	next := *state
	next.Complete, next.Final = false, ""
	next.History = slices.Clone(state.History)
	next.AppendPlanContinuation(j.Turn)
	if err := s.Checkpoint.Save(ctx, j, &next); err != nil {
		return err
	}
	*state = next
	return nil
}
