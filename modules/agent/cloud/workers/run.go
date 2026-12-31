package workers

import (
	"context"
	"errors"
	"fmt"
	"time"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/run"
	"clara/internal/logging"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	store "clara/internal/store/cloud"
)

func (s *Service) Run(ctx context.Context) {
	defer s.Terminals.Shutdown()
	s.Background.Go(func() { s.Terminals.RetryClosures(ctx) })
	defer s.Context.CloseContextWork()
	titlesDone := make(chan struct{})
	go func() {
		defer close(titlesDone)
		s.Titles.Run(ctx)
	}()
	defer func() { <-titlesDone }()
	done := make(chan struct{})
	go func() { defer close(done); s.RunResident(ctx) }()
	defer func() { <-done }()
	defer s.Background.Wait()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		s.Scheduler.RetryStoppingWork()
		if err := s.Dispatch(ctx); err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "agent dispatch failed", "kind", "ordinary", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-s.Wake:
		case <-ticker.C:
		}
	}
}

func (s *Service) Dispatch(ctx context.Context) error {
	pendingEditErr := s.Conversations.ApplyPendingTurnEdits(ctx)
	if err := s.Conversations.PromoteQueues(ctx, conv.KindEQ(conv.KindOrdinary)); err != nil {
		return errors.Join(pendingEditErr, err)
	}
	available := s.Scheduler.Available()
	if available < 1 {
		return pendingEditErr
	}
	rows, err := s.DB.Client.Run.Query().Where(run.KindEQ(run.KindOrdinary), runevents.DispatchableRunState(), run.WakeAtLTE(host.Now()), runevents.WithoutSynchronousQuestion(),
		run.HasConversationWith(conv.PausedEQ(false), conv.Not(conv.HasRunsWith(runevents.UnconfirmedRun())))).
		WithConversation().Order(ent.Asc(run.FieldStartedAt, run.FieldID)).All(store.WithoutDebugLogging(ctx))
	if err != nil {
		return errors.Join(pendingEditErr, err)
	}
	for _, row := range rows {
		chat := row.Edges.Conversation
		if chat == nil {
			continue
		}
		if row.WaitingDeviceID != "" {
			ready, _, err := s.Execution.DesktopWake(ctx, s.DB.Client, chat.AccountID, row)
			if err != nil {
				return errors.Join(pendingEditErr, err)
			}
			if !ready {
				continue
			}
		}
		plan := chat.PlanMode
		if row.PlanMode != nil {
			plan = *row.PlanMode
		}
		j := turnstate.Job{
			Identity:    turnstate.Identity{Turn: row.ID, Conversation: row.ConversationID, Account: chat.AccountID, Kind: string(row.Kind), PlanID: row.PlanID},
			Title:       chat.Title,
			Cwd:         chat.Cwd,
			Plan:        plan,
			ModelAlias:  row.ModelAlias,
			Effort:      row.ReasoningEffort,
			RuntimeMode: row.RuntimeMode,
		}
		if available == 0 {
			break
		}
		run, cancel, ok := s.Scheduler.Acquire(ctx, j.Identity)
		if !ok {
			continue
		}
		available--
		s.Background.Go(func() {
			defer s.Scheduler.Release(j.Identity, cancel)
			if settings, err := runevents.ReadComposerSettings(run, s.DB.Client, j.Account); err == nil && settings.PromptSuggestions {
				j.Suggest = s.Suggestions.Worker(ctx, j)
			}
			if err := s.Execution.Run(run, j); err != nil && run.Err() == nil {
				s.Log.ErrorContext(logging.WithRunID(run, j.Turn), "agent run failed", "conversation_id", j.Conversation,
					"kind", j.Kind, "error_type", fmt.Sprintf("%T", err))
			}
		})
	}
	return pendingEditErr
}
