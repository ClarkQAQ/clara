package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"clara/internal/billing"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/agenttickrun"
	"clara/internal/db/ent/agentticksubscription"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/ent/residentevent"
	runrow "clara/internal/db/ent/run"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/internal/logging"
	"clara/internal/relay"
	"clara/internal/runtimesettings"
	entsql "entgo.io/ent/dialect/sql"
)

const (
	tickPollInterval     = time.Second
	tickExecutionTimeout = 5 * time.Minute
	tickDispatchBatch    = 64
)

type tickResidentInput struct {
	ID, AccountID, ConversationID, ModelAlias, ReasoningEffort string
	Interval                                                   time.Duration
	Trigger                                                    agenttickrun.Trigger
	StartedAt, BaselineAt                                      int64
	PendingFollows                                             []TickSubscription
}

type tickClaim struct {
	input         tickResidentInput
	runID         int64
	agentID       int64
	subscriptions []*ent.AgentTickSubscription
}

func (s *Service) tickSettingsInTx(ctx context.Context, tx *ent.Tx) (runtimesettings.Agent, error) {
	if s.Settings == nil {
		return s.Limits(), nil
	}
	return s.Settings.AgentInTx(ctx, tx)
}

func (s *Service) signalAgentTick() {
	select {
	case s.tickWake <- struct{}{}:
	default:
	}
}

func (s *Service) RunAgentTicks(ctx context.Context) {
	ticker := time.NewTicker(tickPollInterval)
	defer ticker.Stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	var recovered bool
	var interval time.Duration
	for ctx.Err() == nil {
		var err error
		if !recovered {
			err = s.recoverAgentTicks(ctx, now())
			recovered = err == nil
		}
		if recovered {
			interval, err = s.syncAgentTickSchedules(ctx, interval)
		}
		if err == nil && interval > 0 {
			err = s.dispatchAgentTicks(ctx, now(), &workers)
		}
		if err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "agent tick poll failed", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-s.tickWake:
		case <-ticker.C:
		}
	}
}

func (s *Service) dispatchAgentTicks(ctx context.Context, at int64, workers *sync.WaitGroup) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	if err := s.initializeAgentTickSchedules(ctx, at); err != nil {
		return err
	}
	allowed, err := billing.PersonalAgentAccounts(ctx, s.DB.Client, at)
	if err != nil {
		return err
	}
	rows, err := s.DB.ResidentAgent.Query().Where(residentagent.TickNextAtGT(0), residentagent.TickNextAtLTE(at),
		residentagent.PausedEQ(false), residentagent.HasAccountWith(account.DisabledEQ(false), allowed),
		residentagent.Not(residentagent.HasTickRunsWith(agenttickrun.StateEQ(agenttickrun.StateRunning)))).
		Order(ent.Asc(residentagent.FieldTickNextAt, residentagent.FieldID)).Limit(tickDispatchBatch).All(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, row := range rows {
		if !s.Limits().TickEnabled {
			break
		}
		j := job{turn: id.New("tick"), account: row.AccountID, conversation: row.ConversationID}
		work, cancel, ok := s.acquire(ctx, j)
		if !ok {
			continue
		}
		claim, err := s.claimAgentTick(work, row.AccountID, j.turn, at)
		if err != nil || claim == nil {
			s.release(j, cancel)
			failures = errors.Join(failures, err)
			continue
		}
		workers.Go(func() {
			defer func() {
				s.release(j, cancel)
				s.signalAgentTick()
			}()
			s.executeAgentTick(ctx, work, claim)
		})
	}
	return failures
}

func (s *Service) initializeAgentTickSchedules(ctx context.Context, at int64) error {
	unscheduled := []predicate.ResidentAgent{
		residentagent.TickNextAtEQ(0), residentagent.HasAccountWith(account.DisabledEQ(false)),
	}
	needed, err := s.DB.ResidentAgent.Query().Where(unscheduled...).Exist(ctx)
	if err != nil || !needed {
		return err
	}
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.tickSettingsInTx(ctx, tx)
		if err != nil || !settings.TickEnabled {
			return err
		}
		return tx.ResidentAgent.Update().Where(unscheduled...).
			SetTickScheduleBase(at).SetTickNextAt(at + settings.TickInterval.Milliseconds()).Exec(ctx)
	})
}

// Zero suspends dispatch. Preserve earlier requests when shortening the interval or resuming.
func (s *Service) syncAgentTickSchedules(ctx context.Context, previous time.Duration) (time.Duration, error) {
	settings := s.Limits()
	if !settings.TickEnabled {
		return 0, nil
	}
	if previous > 0 && settings.TickInterval >= previous {
		return settings.TickInterval, nil
	}
	var applied time.Duration
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		current, err := s.tickSettingsInTx(ctx, tx)
		if err != nil || !current.TickEnabled {
			return err
		}
		applied = current.TickInterval
		interval := applied.Milliseconds()
		return tx.ResidentAgent.Update().Where(residentagent.TickScheduleBaseGT(0), func(selector *entsql.Selector) {
			selector.Where(entsql.P(func(b *entsql.Builder) {
				b.Ident(selector.C(residentagent.FieldTickNextAt)).WriteOp(entsql.OpGT).
					Ident(selector.C(residentagent.FieldTickScheduleBase)).WriteOp(entsql.OpAdd).Arg(interval)
			}))
		}).Modify(func(update *entsql.UpdateBuilder) {
			update.Set(residentagent.FieldTickNextAt, entsql.ExprFunc(func(b *entsql.Builder) {
				b.Ident(residentagent.FieldTickScheduleBase).WriteOp(entsql.OpAdd).Arg(interval)
			}))
		}).Exec(ctx)
	})
	if err != nil {
		return 0, err
	}
	return applied, nil
}

func (s *Service) claimAgentTick(ctx context.Context, accountID, key string, at int64) (*tickClaim, error) {
	var claim *tickClaim
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.tickSettingsInTx(ctx, tx)
		if err != nil || !settings.TickEnabled {
			return err
		}
		owner, err := s.DB.LockAccount(ctx, tx, accountID)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil || owner.Disabled {
			return err
		}
		rights, err := billing.ResolveRights(ctx, tx.Client(), accountID, at)
		if err != nil || !rights.PersonalAgent {
			return err
		}
		agent, err := tx.ResidentAgent.Query().Where(residentagent.AccountIDEQ(accountID)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil || agent.Paused || agent.TickNextAt <= 0 || agent.TickNextAt > at {
			return err
		}
		active, err := agent.QueryTickRuns().Where(agenttickrun.StateEQ(agenttickrun.StateRunning)).Exist(ctx)
		if err != nil || active {
			return err
		}
		conversation, err := lockOwnedConversation(ctx, s.DB, tx, accountID, agent.ConversationID)
		if err != nil {
			return err
		}
		ready, err := tickConversationReady(ctx, tx, agent.ID, conversation)
		if err != nil || !ready {
			return err
		}
		subscriptions, err := agent.QueryTickSubscriptions().Order(ent.Desc(agentticksubscription.FieldUpdatedAt, agentticksubscription.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		input := tickResidentInput{ID: key, AccountID: accountID, ConversationID: conversation.ID, ModelAlias: conversation.ModelAlias,
			ReasoningEffort: conversation.ReasoningEffort, Interval: settings.TickInterval, StartedAt: at,
			Trigger: agenttickrun.TriggerScheduled, BaselineAt: agent.TickLastFinishedAt}
		for _, sub := range subscriptions {
			if sub.Requested {
				input.Trigger = agenttickrun.TriggerSubscription
				input.PendingFollows = append(input.PendingFollows, tickSubscriptionValue(sub))
			}
		}
		if err := createTickResidentRun(ctx, tx, conversation, key, input.ModelAlias, input.ReasoningEffort); err != nil {
			return err
		}
		run, err := tx.AgentTickRun.Create().SetAgentID(agent.ID).SetKey(key).SetTrigger(input.Trigger).
			SetState(agenttickrun.StateRunning).SetScheduledAt(agent.TickNextAt).SetStartedAt(at).Save(ctx)
		if err != nil {
			return err
		}
		if err := insertEvent(ctx, s.DB, tx, conversation.ID, "", "state", ""); err != nil {
			return err
		}
		claim = &tickClaim{input: input, runID: run.ID, agentID: agent.ID, subscriptions: subscriptions}
		return nil
	})
	return claim, err
}

func tickConversationReady(ctx context.Context, tx *ent.Tx, agentID int64, conversation *ent.Conversation) (bool, error) {
	if conversation.Paused {
		return false, nil
	}
	active, err := conversation.QueryRuns().Where(activeRunState()).Exist(ctx)
	if err != nil || active {
		return false, err
	}
	active, err = contextOperationRunning(ctx, tx.Client(), conversation.ID)
	if err != nil || active {
		return false, err
	}
	if conversation.QueuePaused {
		return true, nil
	}
	queued, err := tx.Submission.Query().Where(queuedSubmissions(conversation.ID)...).Exist(ctx)
	if err != nil || queued {
		return false, err
	}
	pending, err := tx.ResidentEvent.Query().Where(residentevent.AgentIDEQ(agentID), residentevent.RunIDEQ(""),
		residentevent.DeliveredEQ(false), residentevent.KindNEQ("goal"),
		residentevent.Or(residentevent.MessageIDEQ(""), residentevent.And(residentevent.KindEQ("channel"), withoutResidentSubmission()))).Exist(ctx)
	return !pending, err
}

func (s *Service) executeAgentTick(ctx, active context.Context, claim *tickClaim) {
	ctx = logging.WithRunID(ctx, claim.input.ID)
	work, cancel := context.WithTimeout(active, tickExecutionTimeout)
	result, runErr := s.runTickResident(work, claim.input)
	cancel()
	finishedAt := now()
	for ctx.Err() == nil {
		saveErr := s.finishAgentTick(ctx, claim, result, runErr, finishedAt)
		if saveErr == nil {
			return
		}
		s.Log.ErrorContext(ctx, "agent tick settlement failed", "error_type", fmt.Sprintf("%T", saveErr))
		select {
		case <-ctx.Done():
			return
		case <-time.After(tickPollInterval):
		}
	}
}

func (s *Service) finishAgentTick(ctx context.Context, claim *tickClaim, result tickResidentResult, runErr error, at int64) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.tickSettingsInTx(ctx, tx)
		if err != nil {
			return err
		}
		owner, err := s.DB.LockAccount(ctx, tx, claim.input.AccountID)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		agent, err := tx.ResidentAgent.Get(ctx, claim.agentID)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		run, err := agent.QueryTickRuns().Where(agenttickrun.IDEQ(claim.runID), agenttickrun.StateEQ(agenttickrun.StateRunning)).Only(ctx)
		if err != nil {
			return ent.MaskNotFound(err)
		}

		paused := owner.Disabled || agent.Paused
		canceled := errors.Is(runErr, context.Canceled)
		var checked int
		if !paused && !canceled {
			var reported []string
			if runErr == nil {
				reported = result.CheckedFollowIDs
			}
			checked, err = settleTickFollows(ctx, tx, agent.ID, claim.subscriptions, reported, at)
			if err != nil {
				return err
			}
		}
		pending, err := agent.QueryTickSubscriptions().Where(agentticksubscription.RequestedEQ(true)).Exist(ctx)
		if err != nil {
			return err
		}

		updateAgent := agent.Update().SetTickScheduleBase(at).SetTickLastFinishedAt(at)
		updateRun := run.Update().SetFinishedAt(at).SetChecked(checked)
		state, residentState := agenttickrun.StateDiscarded, runrow.StateCompleted
		reason, organizationState := "no_update", "unchanged"
		var next time.Duration
		switch {
		case paused:
			state, residentState = agenttickrun.StateInterrupted, runrow.StateInterrupted
			reason, organizationState = "paused", ""
		case canceled:
			state, residentState = agenttickrun.StateInterrupted, runrow.StateInterrupted
			reason, organizationState = "execution_interrupted", ""
		case runErr != nil:
			state, residentState = agenttickrun.StateFailed, runrow.StateFailed
			reason, organizationState = tickFailureReason(runErr), "failed"
			updateRun.SetOrganizationReason(reason)
		default:
			if result.Acted {
				state, reason = agenttickrun.StateCommitted, "organization_completed"
			}
			if state == agenttickrun.StateCommitted || result.Summary != "" || checked > 0 {
				organizationState = "completed"
			}
			updateRun.SetOrganizationSummary(result.Summary)
			next = result.NextAfter
		}
		updateAgent.SetTickNextAt(agentTickNextAt(at, settings.TickInterval, next, pending))
		if err := finishTickResidentRun(ctx, tx, claim.input.ID, residentState, at); err != nil {
			return err
		}
		if err := updateAgent.Exec(ctx); err != nil {
			return err
		}
		if err := updateRun.SetState(state).SetReason(reason).SetOrganizationState(organizationState).Exec(ctx); err != nil {
			return err
		}
		return insertEvent(ctx, s.DB, tx, agent.ConversationID, "", "state", "")
	})
}

func tickFailureReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, relay.ErrModel):
		return "model_unavailable"
	case errors.Is(err, ErrPersonalAgent):
		return "personal_agent_unavailable"
	default:
		return "organization_failed"
	}
}

func settleTickFollows(ctx context.Context, tx *ent.Tx, agentID int64, selected []*ent.AgentTickSubscription, reported []string, at int64) (int, error) {
	checkedIDs := make(map[string]bool, len(reported))
	for _, id := range reported {
		checkedIDs[id] = true
	}
	var checked int
	for _, follow := range selected {
		reviewed := checkedIDs[follow.ID]
		if !follow.Requested && !reviewed {
			continue
		}
		update := tx.AgentTickSubscription.Update().Where(agentticksubscription.AgentIDEQ(agentID),
			agentticksubscription.IDEQ(follow.ID), agentticksubscription.RevisionEQ(follow.Revision))
		if follow.Requested {
			update.SetRequested(false)
		}
		if reviewed {
			update.SetLastAttemptAt(at).SetLastCheckedAt(at)
		}
		count, err := update.Save(ctx)
		if err != nil {
			return 0, err
		}
		if reviewed {
			checked += count
		}
	}
	return checked, nil
}

func agentTickNextAt(at int64, interval, requested time.Duration, pending bool) int64 {
	if pending {
		return at
	}
	if requested <= 0 || requested > interval {
		requested = interval
	}
	return at + requested.Milliseconds()
}

func (s *Service) recoverAgentTicks(ctx context.Context, at int64) error {
	rows, err := s.DB.AgentTickRun.Query().Where(agenttickrun.StateEQ(agenttickrun.StateRunning)).WithAgent().All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		agent, err := row.Edges.AgentOrErr()
		if err != nil {
			return err
		}
		claim := &tickClaim{agentID: agent.ID, runID: row.ID, input: tickResidentInput{
			ID: row.Key, AccountID: agent.AccountID, ConversationID: agent.ConversationID,
		}}
		if err := s.interruptAgentTick(ctx, claim, at); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) interruptAgentTick(ctx context.Context, claim *tickClaim, at int64) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.tickSettingsInTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := s.DB.LockAccount(ctx, tx, claim.input.AccountID); err != nil {
			return ent.MaskNotFound(err)
		}
		updated, err := tx.AgentTickRun.Update().Where(agenttickrun.IDEQ(claim.runID), agenttickrun.StateEQ(agenttickrun.StateRunning)).
			SetState(agenttickrun.StateInterrupted).SetReason("server_restarted").SetFinishedAt(at).Save(ctx)
		if err != nil || updated == 0 {
			return err
		}
		if err := finishTickResidentRun(ctx, tx, claim.input.ID, runrow.StateInterrupted, at); err != nil {
			return err
		}
		pending, err := tx.AgentTickSubscription.Query().Where(agentticksubscription.AgentIDEQ(claim.agentID),
			agentticksubscription.RequestedEQ(true)).Exist(ctx)
		if err != nil {
			return err
		}
		if err := tx.ResidentAgent.UpdateOneID(claim.agentID).
			SetTickScheduleBase(at).SetTickLastFinishedAt(at).
			SetTickNextAt(agentTickNextAt(at, settings.TickInterval, 0, pending)).Exec(ctx); err != nil {
			return err
		}
		return insertEvent(ctx, s.DB, tx, claim.input.ConversationID, "", "state", "")
	})
}
