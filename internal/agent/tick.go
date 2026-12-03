package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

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
	entsql "entgo.io/ent/dialect/sql"
)

const (
	defaultAgentTickInterval = 2 * time.Hour
	tickPollInterval         = time.Second
	tickExecutionTimeout     = 5 * time.Minute
	tickDispatchBatch        = 64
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

func (s *Service) agentTickInterval() time.Duration {
	if s.TickInterval > 0 {
		return s.TickInterval
	}
	return defaultAgentTickInterval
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
	for ctx.Err() == nil {
		var err error
		if !recovered {
			err = s.recoverAgentTicks(ctx, now())
			if err == nil {
				err = s.capAgentTickSchedules(ctx)
			}
			recovered = err == nil
		}
		if recovered {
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
	rows, err := s.DB.ResidentAgent.Query().Where(residentagent.TickNextAtGT(0), residentagent.TickNextAtLTE(at),
		residentagent.PausedEQ(false), residentagent.HasAccountWith(account.DisabledEQ(false)),
		residentagent.Not(residentagent.HasTickRunsWith(agenttickrun.StateEQ(agenttickrun.StateRunning)))).
		Order(ent.Asc(residentagent.FieldTickNextAt, residentagent.FieldID)).Limit(tickDispatchBatch).All(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, row := range rows {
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
		return tx.ResidentAgent.Update().Where(unscheduled...).
			SetTickScheduleBase(at).SetTickNextAt(at + s.agentTickInterval().Milliseconds()).Exec(ctx)
	})
}

func (s *Service) capAgentTickSchedules(ctx context.Context) error {
	interval := s.agentTickInterval().Milliseconds()
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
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
}

func (s *Service) claimAgentTick(ctx context.Context, accountID, key string, at int64) (*tickClaim, error) {
	var claim *tickClaim
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		owner, err := s.DB.LockAccount(ctx, tx, accountID)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil || owner.Disabled {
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
			ReasoningEffort: conversation.ReasoningEffort, Interval: s.agentTickInterval(), StartedAt: at, Trigger: agenttickrun.TriggerScheduled}
		previous, err := agent.QueryTickRuns().Where(agenttickrun.FinishedAtGT(0)).Order(ent.Desc(agenttickrun.FieldID)).
			Select(agenttickrun.FieldFinishedAt).First(ctx)
		if err == nil {
			input.BaselineAt = previous.FinishedAt
		} else if !ent.IsNotFound(err) {
			return err
		}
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
			SetState(agenttickrun.StateRunning).SetScheduledAt(agent.TickNextAt).SetStartedAt(at).
			SetContextVersion(agent.TickContextVersion).Save(ctx)
		if err != nil {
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
	var result tickResidentResult
	runErr := s.checkAgentTickQuota(work, claim.input.AccountID)
	if runErr == nil {
		result, runErr = s.runTickResident(work, claim.input)
	}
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

func (s *Service) checkAgentTickQuota(ctx context.Context, account string) error {
	limit := s.Limits().QuotaTokensPerMonth
	if limit <= 0 {
		return nil
	}
	used, err := monthUsage(ctx, s.DB.Client, account)
	if err != nil {
		return err
	}
	if used >= limit {
		return ErrTokenQuota
	}
	return nil
}

func (s *Service) finishAgentTick(ctx context.Context, claim *tickClaim, result tickResidentResult, runErr error, at int64) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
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

		updateAgent := agent.Update().SetTickScheduleBase(at)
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
			var memory string
			if result.Memory != nil {
				memory = normalizeHeartbeatMemory(*result.Memory)
			}
			memoryChanged := result.Memory != nil && memory != normalizeHeartbeatMemory(agent.TickMemory)
			summary := result.Summary
			if memoryChanged {
				updateAgent.SetTickMemory(memory).AddTickContextVersion(1)
				updateRun.SetContextVersion(agent.TickContextVersion + 1)
				if summary == "" {
					summary = result.MemoryReason
				}
			}
			if memoryChanged || result.Acted {
				state, reason = agenttickrun.StateCommitted, "organization_completed"
			}
			if state == agenttickrun.StateCommitted || summary != "" || checked > 0 {
				organizationState = "completed"
			}
			updateRun.SetOrganizationSummary(summary)
			next = result.NextAfter
		}
		updateAgent.SetTickNextAt(agentTickNextAt(at, claim.input.Interval, next, pending))
		if err := finishTickResidentRun(ctx, tx, claim.input.ID, residentState, at); err != nil {
			return err
		}
		if err := updateAgent.Exec(ctx); err != nil {
			return err
		}
		return updateRun.SetState(state).SetReason(reason).SetOrganizationState(organizationState).Exec(ctx)
	})
}

func tickFailureReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, relay.ErrModel):
		return "model_unavailable"
	case errors.Is(err, ErrTokenQuota):
		return "token_quota"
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
		claim := &tickClaim{agentID: agent.ID, runID: row.ID, input: tickResidentInput{ID: row.Key, AccountID: agent.AccountID, Interval: s.agentTickInterval()}}
		if err := s.interruptAgentTick(ctx, claim, at); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) interruptAgentTick(ctx context.Context, claim *tickClaim, at int64) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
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
		return tx.ResidentAgent.UpdateOneID(claim.agentID).
			SetTickScheduleBase(at).SetTickNextAt(agentTickNextAt(at, claim.input.Interval, 0, pending)).Exec(ctx)
	})
}
