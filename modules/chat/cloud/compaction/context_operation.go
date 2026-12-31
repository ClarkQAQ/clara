package compaction

import (
	"context"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/run"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/models/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

const ContextOperationEvent = "context.operation"

func InsertContextOperation(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn, operation, action string) error {
	sequence, err := chatlog.LatestMessageSequence(ctx, tx.Client(), conversation)
	if err != nil {
		return err
	}
	if err := tx.ContextOperation.Create().SetKey(operation).SetConversationID(conversation).SetTurnID(turn).
		SetAction(contextoperation.Action(action)).SetState(contextoperation.StateRunning).SetAfterMessageSequence(sequence).
		SetStartedAt(host.Now()).Exec(ctx); err != nil {
		return err
	}
	return runevents.InsertEvent(ctx, db, tx, conversation, turn, ContextOperationEvent, "")
}

func (s *Service) StartRunOperation(ctx context.Context, j turnstate.Job, action string) (string, error) {
	operation := id.New("context")
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.Conversation); err != nil {
			return err
		}
		active, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation), run.StateEQ(run.StateRunning)).Exist(ctx)
		if err != nil {
			return err
		}
		if !active {
			return context.Canceled
		}
		return InsertContextOperation(ctx, s.DB, tx, j.Conversation, j.Turn, operation, action)
	})
	if err != nil {
		return "", err
	}
	return operation, nil
}

func FinishContextOperation(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, operation, state string) error {
	if _, err := db.LockConversation(ctx, tx, conversation); err != nil {
		return ent.MaskNotFound(err)
	}
	count, err := tx.ContextOperation.Update().Where(contextoperation.KeyEQ(operation), contextoperation.ConversationIDEQ(conversation),
		contextoperation.StateEQ(contextoperation.StateRunning)).SetState(contextoperation.State(state)).SetFinishedAt(host.Now()).Save(ctx)
	if err != nil || count == 0 {
		return err
	}
	return runevents.InsertEvent(ctx, db, tx, conversation, "", ContextOperationEvent, "")
}

func FinishRunContextOperations(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn, except, state string) error {
	count, err := tx.ContextOperation.Update().Where(contextoperation.ConversationIDEQ(conversation), contextoperation.TurnIDEQ(turn),
		runevents.ActiveContextOperationState(), contextoperation.KeyNEQ(except)).
		SetState(contextoperation.State(state)).SetFinishedAt(host.Now()).Save(ctx)
	if err != nil || count == 0 {
		return err
	}
	return runevents.InsertEvent(ctx, db, tx, conversation, turn, ContextOperationEvent, "")
}

func (s *Service) Compress(ctx context.Context, account, conversation string) error {
	return s.rewriteContext(ctx, account, conversation, "compress")
}

func (s *Service) Fold(ctx context.Context, account, conversation string) error {
	return s.rewriteContext(ctx, account, conversation, "fold")
}

func (s *Service) rewriteContext(ctx context.Context, account, conversation, action string) error {
	operation := id.New("context")
	work, done, err := s.registerContextWork(ctx, operation)
	if err != nil {
		return err
	}
	defer done()

	var selected *ent.Conversation
	var source chatlog.HistorySource
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		var err error
		selected, err = runevents.MutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if selected.Kind == "clara" {
			if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
		}
		if selected.GroupID != "" {
			if _, err := turnstate.ReadProject(ctx, tx.Client(), account, selected.GroupID); err != nil {
				return err
			}
		}
		if err := runevents.EnsureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		source, err = chatlog.ReadHistory(ctx, tx, conversation)
		if err != nil {
			return err
		}
		return InsertContextOperation(ctx, s.DB, tx, conversation, "", operation, action)
	})
	if err != nil {
		return err
	}

	var history []model.Message
	var next prompt.Window
	if action == "fold" {
		history, err = runevents.FoldedHistory(source.History)
		if err == nil && source.Window.Version != 0 {
			next, err = source.Window.Remap(history, prompt.FoldedAnchors(source.History))
		}
	} else {
		if selected.Temporary {
			work = relay.WithoutRequestBodyLogging(work)
		}
		history, next, err = s.CompactWindow(work, selected, operation, source.History, source.Window)
	}
	rewriteErr := err
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.Settings.Limits().PersistTimeout)
	defer cancel()
	var ownsOperation bool
	err = s.DB.Write(cleanup, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(cleanup, tx, conversation); err != nil {
			return ent.MaskNotFound(err)
		}
		active, err := tx.ContextOperation.Query().Where(runevents.ManualContextOperation(conversation)...).Only(cleanup)
		if ent.IsNotFound(err) || (err == nil && (active.Key != operation || active.State == contextoperation.StateStopping)) {
			return nil
		}
		if err != nil {
			return err
		}
		ownsOperation = true
		if work.Err() != nil {
			rewriteErr = work.Err()
		}
		if rewriteErr == nil {
			rewriteErr = chatlog.InstallAgentHistory(cleanup, tx, conversation, source.Version, history, next)
		}
		if rewriteErr != nil {
			state := "failed"
			if work.Err() != nil {
				state = "interrupted"
			}
			return pauseAfterContextOperation(cleanup, s.DB, tx, conversation, operation, state)
		}
		return FinishContextOperation(cleanup, s.DB, tx, conversation, operation, "completed")
	})
	s.Signal()
	if err != nil || !ownsOperation {
		return err
	}
	return rewriteErr
}

func (s *Service) CompactHistory(ctx context.Context, selected *ent.Conversation, operation string, source []model.Message) ([]model.Message, error) {
	history, _, err := s.CompactWindow(ctx, selected, operation, source, prompt.Window{})
	return history, err
}

func (s *Service) CompactWindow(ctx context.Context, selected *ent.Conversation, operation string, source []model.Message, window prompt.Window) ([]model.Message, prompt.Window, error) {
	var next prompt.Window
	language, err := s.LanguageModel(ctx, selected.AccountID, selected.ModelAlias, selected.ReasoningEffort)
	if err != nil || language == nil {
		return nil, next, host.ErrInvalid
	}
	compactor := prompting.ModelCompactor(language, s.Settings)
	compactor.Force = true
	compactor.OnRetry = func(ctx context.Context, attempt int, cause *core.ProviderError, delay time.Duration) {
		s.Retry.EmitCompactionRetry(ctx, selected.ID, operation, attempt, cause, delay)
	}
	j := turnstate.Job{
		Identity: turnstate.Identity{Account: selected.AccountID, Conversation: selected.ID, Kind: string(selected.Kind)},
	}
	refs, err := s.History.ModelMessageReferences(ctx, j, source)
	if err != nil {
		return nil, next, err
	}
	// A saved window ends at dispatch. Include the answer appended since then
	// while replaying only the historical context visible to the summarizer.
	prior := prompting.SummaryWindow(window)
	_, prior, err = prior.Prepare(source, prior.Snapshot)
	if err != nil {
		return nil, next, err
	}
	compactor.Transcript = func(history []model.Message) ([]model.Message, error) {
		messages, err := prior.Prefix(history)
		return refs.Project(messages), err
	}
	compactor.AssembleCompacted = func(candidate []model.Message, anchors []int) ([]model.Message, error) {
		if window.Version == 0 {
			return refs.Project(candidate), nil
		}
		var request []model.Message
		request, next, err = (prompting.Request{}).PrepareCompactedWindow(candidate, anchors, window)
		return refs.Project(request), err
	}
	history, err := compactor.Fit(relay.WithModelCall(ctx), language, prompting.AgentBase(language, ""), source, nil)
	if err != nil || len(history) == 0 {
		return nil, next, host.ErrInvalid
	}
	return history, next, nil
}

func pauseAfterContextOperation(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, operation, state string) error {
	if err := FinishContextOperation(ctx, db, tx, conversation, operation, state); err != nil {
		return err
	}
	if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(true).Exec(ctx); err != nil {
		return err
	}
	return runevents.QueueChanged(ctx, db, tx, conversation)
}

func (s *Service) Stop(ctx context.Context, account, conversation, operation string) error {
	var stopped bool
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := runevents.MutableConversation(ctx, s.DB, tx, account, conversation); err != nil {
			return err
		}
		active, err := tx.ContextOperation.Query().Where(runevents.ManualContextOperation(conversation)...).Only(ctx)
		if ent.IsNotFound(err) || (err == nil && active.Key != operation) {
			return nil
		}
		if err != nil {
			return err
		}
		stopped = true
		return s.BeginContextStop(ctx, tx, conversation, active)
	})
	if err == nil && stopped {
		s.CancelStoppingContext(conversation, operation)
	}
	return err
}

func (s *Service) BeginContextStop(ctx context.Context, tx *ent.Tx, conversation string, active *ent.ContextOperation) error {
	if active.State == contextoperation.StateStopping {
		return nil
	}
	if err := tx.ContextOperation.UpdateOneID(active.ID).SetState(contextoperation.StateStopping).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(true).Exec(ctx); err != nil {
		return err
	}
	if err := runevents.QueueChanged(ctx, s.DB, tx, conversation); err != nil {
		return err
	}
	return runevents.InsertEvent(ctx, s.DB, tx, conversation, "", ContextOperationEvent, "")
}

func (s *Service) CancelStoppingContext(conversation, operation string) {
	s.mu.Lock()
	s.stoppingContexts[operation] = conversation
	cancel := s.contextCancels[operation]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	} else {
		s.SettleStoppingContext(conversation, operation)
	}
}

func (s *Service) SettleStoppingContext(conversation, operation string) {
	ctx, cancel := context.WithTimeout(context.Background(), s.Settings.Limits().PersistTimeout)
	defer cancel()
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, conversation); err != nil {
			return ent.MaskNotFound(err)
		}
		return s.finishStoppingContext(ctx, tx, conversation, operation)
	})
	if err != nil {
		s.Log.ErrorContext(ctx, "context stop finalization failed", "conversation_id", conversation, "operation_id", operation, "error", err)
		return
	}
	s.mu.Lock()
	delete(s.stoppingContexts, operation)
	s.mu.Unlock()
	s.Signal()
}

func (s *Service) finishStoppingContext(ctx context.Context, tx *ent.Tx, conversation, operation string) error {
	count, err := tx.ContextOperation.Update().Where(contextoperation.KeyEQ(operation), contextoperation.ConversationIDEQ(conversation),
		contextoperation.TurnIDEQ(""), contextoperation.StateEQ(contextoperation.StateStopping)).SetState(contextoperation.StateStopped).SetFinishedAt(host.Now()).Save(ctx)
	if err != nil || count == 0 {
		return err
	}
	return runevents.InsertEvent(ctx, s.DB, tx, conversation, "", ContextOperationEvent, "")
}

func (s *Service) Recover(ctx context.Context) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		items, err := tx.ContextOperation.Query().Where(contextoperation.TurnIDEQ(""), runevents.ActiveContextOperationState()).
			Order(ent.Asc(contextoperation.FieldConversationID)).All(ctx)
		if err != nil {
			return err
		}
		for _, item := range items {
			if _, err := s.DB.LockConversation(ctx, tx, item.ConversationID); err != nil {
				if ent.IsNotFound(err) {
					continue
				}
				return err
			}
			if item.State == contextoperation.StateStopping {
				err = s.finishStoppingContext(ctx, tx, item.ConversationID, item.Key)
			} else {
				err = pauseAfterContextOperation(ctx, s.DB, tx, item.ConversationID, item.Key, "interrupted")
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) registerContextWork(ctx context.Context, operation string) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.contextClosing {
		return nil, nil, context.Canceled
	}
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.contextCancels[operation] = cancel
	s.contextWorkers.Add(1)
	return work, func() {
		cancel()
		s.mu.Lock()
		delete(s.contextCancels, operation)
		conversation := s.stoppingContexts[operation]
		s.mu.Unlock()
		if conversation != "" {
			s.SettleStoppingContext(conversation, operation)
		}
		s.contextWorkers.Done()
	}, nil
}

func (s *Service) CancelContextWork(operation string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel := s.contextCancels[operation]; cancel != nil {
		cancel()
	}
}

func (s *Service) CloseContextWork() {
	s.mu.Lock()
	s.contextClosing = true
	for _, entry := range s.summaries {
		select {
		case <-entry.Work.Done():
			// The release worker can still checkpoint this completed result.
		default:
			entry.Work.Close()
		}
	}
	for _, cancel := range s.contextCancels {
		cancel()
	}
	s.mu.Unlock()
	s.contextWorkers.Wait()
}
