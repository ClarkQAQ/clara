package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/agenttickrun"
	"clara/ent/cloud/agentticksubscription"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	runrow "clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/apperror"
	"clara/internal/billing"
	"clara/internal/device"
	"clara/internal/logging"
	"clara/internal/relay"
	"clara/internal/runtimesettings"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/util/id"
	entsql "entgo.io/ent/dialect/sql"
)

const (
	tickPollInterval  = time.Second
	tickDispatchBatch = 64
)

var errTickYield = errors.New("foreground input is ready")

// A heartbeat owns a separate context, so foreground input stays queued until
// the worker releases its slot. Never abandon a batch with external effects.
func (s *Service) checkTickForeground(ctx context.Context, j job) error {
	if j.tick == nil || j.tick.effectStarted {
		return nil
	}
	return s.DB.Read(ctx, func(tx *ent.Tx) error {
		chat, err := tx.Conversation.Get(ctx, j.conversation)
		if err != nil || chat.Paused || chat.QueuePaused {
			return err
		}
		queued, err := tx.Submission.Query().Where(queuedSubmissions(chat.ID)...).
			Where(submission.ModeEQ(submission.ModeSteer), submission.RoleEQ("user")).Exist(ctx)
		if err != nil {
			return err
		}
		if !queued {
			queued, err = tx.ResidentEvent.Query().Where(residentevent.HasAgentWith(residentagent.ConversationIDEQ(chat.ID)),
				residentevent.RunIDEQ(""), residentevent.DeliveredEQ(false), residentevent.KindEQ("channel"),
				residentevent.MessageIDNEQ(""), withoutResidentSubmission()).Exist(ctx)
			if err != nil {
				return err
			}
		}
		if queued {
			return errTickYield
		}
		return nil
	})
}

// A yielded step never reaches OnStepFinish. Account for its model usage once,
// including when foreground input arrived during an earlier read-only batch.
func (s *Service) checkTickTools(ctx context.Context, j job, usage model.Usage, first bool) error {
	if err := s.checkTickForeground(ctx, j); !errors.Is(err, errTickYield) {
		return err
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
			return err
		}
		if first {
			if err := recordContextUsage(ctx, tx, j, usage); err != nil {
				return err
			}
		}
		return recordUsage(ctx, tx, j.account, usage)
	}); err != nil {
		return err
	}
	return errTickYield
}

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
	inputSequence int64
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
	ctx = store.WithoutDebugLogging(ctx)
	if err := s.initializeAgentTickSchedules(ctx, at); err != nil {
		return err
	}
	allowed, err := billing.PersonalAgentAccounts(ctx, s.DB.Client, at)
	if err != nil {
		return err
	}
	due := s.DB.ResidentAgent.Query().Where(residentagent.TickNextAtGT(0), residentagent.TickNextAtLTE(at),
		residentagent.PausedEQ(false), residentagent.HasAccountWith(account.DisabledEQ(false), allowed),
		residentagent.Not(residentagent.HasTickRunsWith(agenttickrun.StateEQ(agenttickrun.StateRunning)))).
		Order(ent.Asc(residentagent.FieldTickNextAt, residentagent.FieldID)).Limit(tickDispatchBatch)
	// A page full of busy conversations must not hide later eligible accounts.
	var failures error
	var cursor *ent.ResidentAgent
	started := 0
	for {
		page := due.Clone()
		if cursor != nil {
			page.Where(residentagent.Or(residentagent.TickNextAtGT(cursor.TickNextAt), residentagent.And(residentagent.TickNextAtEQ(cursor.TickNextAt), residentagent.IDGT(cursor.ID))))
		}
		rows, err := page.All(ctx)
		if err != nil {
			return errors.Join(failures, err)
		}
		for _, row := range rows {
			if !s.Limits().TickEnabled || started == tickDispatchBatch {
				return failures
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
			started++
			workers.Go(func() {
				defer func() {
					s.release(j, cancel)
					s.signalAgentTick()
				}()
				s.executeAgentTick(ctx, work, claim)
			})
		}
		if len(rows) < tickDispatchBatch || started == tickDispatchBatch {
			return failures
		}
		cursor = rows[len(rows)-1]
	}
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
		// Only an explicitly conditional extra check can be skipped. Time-based
		// work and remote subscriptions have no local no-change proof.
		sequence, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation.ID), message.RoleIn("user", "channel")).
			Order(ent.Desc(message.FieldID)).FirstID(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		regularAt := min(agent.TickRegularAt, agent.TickScheduleBase+settings.TickInterval.Milliseconds())
		if regularAt > at && len(subscriptions) == 0 && sequence == agent.TickLocalSequence {
			if err := agent.Update().SetTickNextAt(regularAt).SetTickRegularAt(0).Exec(ctx); err != nil {
				return err
			}
			if err := tx.AgentTickRun.Create().SetAgentID(agent.ID).SetKey(key).SetTrigger(input.Trigger).
				SetState(agenttickrun.StateDiscarded).SetReason("no_new_messages").SetOrganizationState("unchanged").
				SetScheduledAt(agent.TickNextAt).SetStartedAt(at).SetFinishedAt(at).Exec(ctx); err != nil {
				return err
			}
			return insertEvent(ctx, s.DB, tx, conversation.ID, "", "state", "")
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
		claim = &tickClaim{input: input, runID: run.ID, agentID: agent.ID, inputSequence: sequence, subscriptions: subscriptions}
		return nil
	})
	return claim, err
}

func tickConversationReady(ctx context.Context, tx *ent.Tx, agentID int64, conversation *ent.Conversation) (bool, error) {
	if conversation.Paused {
		return false, nil
	}
	active, err := conversation.QueryRuns().Where(runrow.Or(activeRunState(), unconfirmedRun())).Exist(ctx)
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
		residentevent.DeliveredEQ(false),
		residentevent.Or(residentevent.MessageIDEQ(""), residentevent.And(residentevent.KindEQ("channel"), withoutResidentSubmission()))).Exist(ctx)
	return !pending, err
}

func (s *Service) executeAgentTick(ctx, active context.Context, claim *tickClaim) {
	ctx = logging.WithRunID(ctx, claim.input.ID)
	work, cancel := context.WithTimeout(active, s.Blobs.Limits().TickTimeout)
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

		if unknown, err := tickDesktopOutstanding(ctx, tx, claim.input.ID); err != nil {
			return err
		} else if unknown {
			runErr = errDesktopUnknown
		}
		paused := owner.Disabled || agent.Paused
		canceled := errors.Is(runErr, context.Canceled)
		var checked int
		if !paused && runErr == nil {
			checked, err = settleTickFollows(ctx, tx, agent.ID, claim.subscriptions, result.CheckedFollowIDs, at)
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
		case errors.Is(runErr, errDesktopUnknown):
			state, residentState = agenttickrun.StateInterrupted, runrow.StateInterrupted
			reason, organizationState = device.DesktopOutcomeUnknown, ""
		case paused:
			state, residentState = agenttickrun.StateInterrupted, runrow.StateInterrupted
			reason, organizationState = "paused", ""
		case errors.Is(runErr, errTickYield):
			reason, organizationState = "foreground_input", ""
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
			updateAgent.SetTickLocalSequence(claim.inputSequence).SetTickRegularAt(0)
			if result.OnlyIfNewMessages && next > 0 && next < settings.TickInterval {
				deadline := at + settings.TickInterval.Milliseconds()
				if agent.TickRegularAt > run.StartedAt {
					deadline = min(deadline, agent.TickRegularAt)
				}
				updateAgent.SetTickRegularAt(deadline)
			}
		}
		nextAt := agentTickNextAt(at, settings.TickInterval, next, pending)
		if runErr != nil && !paused && !canceled && !errors.Is(runErr, errTickYield) && agent.TickNextAt == run.ScheduledAt {
			// Keep failed follow requests without retrying the same revision in a tight loop.
			nextAt = at + settings.TickInterval.Milliseconds()
		}
		if agent.TickRegularAt > run.StartedAt {
			nextAt = min(nextAt, agent.TickRegularAt)
		}
		updateAgent.SetTickNextAt(nextAt)
		if err := s.finishTickResidentRun(ctx, tx, claim, residentState, reason, at); err != nil {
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
			update.SetLastCheckedAt(at)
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
		reason := "server_restarted"
		if unknown, err := tickDesktopOutstanding(ctx, tx, claim.input.ID); err != nil {
			return err
		} else if unknown {
			reason = device.DesktopOutcomeUnknown
		}
		updated, err := tx.AgentTickRun.Update().Where(agenttickrun.IDEQ(claim.runID), agenttickrun.StateEQ(agenttickrun.StateRunning)).
			SetState(agenttickrun.StateInterrupted).SetReason(reason).SetFinishedAt(at).Save(ctx)
		if err != nil || updated == 0 {
			return err
		}
		if err := s.finishTickResidentRun(ctx, tx, claim, runrow.StateInterrupted, reason, at); err != nil {
			return err
		}
		pending, err := tx.AgentTickSubscription.Query().Where(agentticksubscription.AgentIDEQ(claim.agentID),
			agentticksubscription.RequestedEQ(true)).Exist(ctx)
		if err != nil {
			return err
		}
		agent, err := tx.ResidentAgent.Get(ctx, claim.agentID)
		if err != nil {
			return err
		}
		next := agentTickNextAt(at, settings.TickInterval, 0, pending)
		if agent.TickRegularAt > 0 {
			next = min(next, agent.TickRegularAt)
		}
		if err := agent.Update().SetTickScheduleBase(at).SetTickLastFinishedAt(at).SetTickNextAt(next).Exec(ctx); err != nil {
			return err
		}
		return insertEvent(ctx, s.DB, tx, claim.input.ConversationID, "", "state", "")
	})
}

func tickDesktopOutstanding(ctx context.Context, tx *ent.Tx, key string) (bool, error) {
	row, err := tx.Run.Query().Where(runrow.IDEQ(key)).Select(runrow.FieldError).Only(ctx)
	if err != nil {
		return false, ent.MaskNotFound(err)
	}
	_, detail := apperror.Decode(row.Error)
	return detail.Reason == device.DesktopOutcomeUnknown, nil
}
