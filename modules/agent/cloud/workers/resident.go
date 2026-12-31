package workers

import (
	"context"
	"fmt"
	"time"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/run"
	"clara/internal/logging"
	"clara/internal/selected/billing/cloud"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	store "clara/internal/store/cloud"
)

func (r *Service) RunResident(ctx context.Context) {
	defer r.personalWorkers.Wait()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.DispatchResident(ctx); err != nil && ctx.Err() == nil {
			r.Log.ErrorContext(ctx, "agent dispatch failed", "kind", "clara", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-r.PersonalWake:
		case <-ticker.C:
		}
	}
}

func (r *Service) DispatchResident(ctx context.Context) error {
	s := r
	allowed, err := billing.PersonalAgentAccounts(store.WithoutDebugLogging(ctx), s.DB.Client, host.Now())
	if err != nil {
		return err
	}
	if err := s.Conversations.PromoteQueues(ctx, conv.KindEQ(conv.KindClara), conv.HasAccountWith(allowed)); err != nil {
		return err
	}
	if err := r.Conversations.PromoteEvents(ctx, residentagent.HasAccountWith(allowed)); err != nil {
		return err
	}
	rows, err := s.DB.Client.Run.Query().Where(run.KindEQ(run.KindClara), runevents.DispatchableRunState(), run.BackgroundTickEQ(false),
		run.HasConversationWith(conv.Not(conv.HasRunsWith(runevents.UnconfirmedRun())), conv.HasAccountWith(allowed),
			conv.HasResidentAgentsWith(residentagent.PausedEQ(false)))).
		WithConversation().Order(ent.Asc(run.FieldStartedAt, run.FieldID)).All(store.WithoutDebugLogging(ctx))
	if err != nil {
		return err
	}
	for _, row := range rows {
		chat := row.Edges.Conversation
		if chat == nil {
			continue
		}
		j := turnstate.Job{
			Identity:   turnstate.Identity{Turn: row.ID, Conversation: chat.ID, Account: chat.AccountID, Kind: "clara"},
			Title:      chat.Title,
			Cwd:        chat.Cwd,
			ModelAlias: row.ModelAlias,
			Effort:     row.ReasoningEffort,
		}
		run, cancel, ok := s.Scheduler.Acquire(ctx, j.Identity)
		if !ok {
			continue
		}
		r.personalWorkers.Go(func() {
			defer s.Scheduler.Release(j.Identity, cancel)
			if err := s.Execution.Execute(run, j, r.Execution.StreamResident, r.Execution.CheckReply); err != nil && run.Err() == nil {
				s.Log.ErrorContext(logging.WithRunID(run, j.Turn), "agent run failed", "conversation_id", j.Conversation,
					"kind", j.Kind, "error_type", fmt.Sprintf("%T", err))
			}
		})
	}
	return nil
}
