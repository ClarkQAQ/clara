package agent

import (
	"context"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/run"
	"clara/internal/relay"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

const contextOperationEvent = "context.operation"

func contextOperationRunning(ctx context.Context, client *ent.Client, conversation string) (bool, error) {
	return client.ContextOperation.Query().Where(contextoperation.ConversationIDEQ(conversation),
		activeContextOperationState()).Exist(ctx)
}

func activeContextOperationState() predicate.ContextOperation {
	return contextoperation.StateIn(contextoperation.StateRunning, contextoperation.StateStopping)
}

func manualContextOperation(conversation string) []predicate.ContextOperation {
	return []predicate.ContextOperation{contextoperation.ConversationIDEQ(conversation), contextoperation.TurnIDEQ(""),
		activeContextOperationState()}
}

func insertContextOperation(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn, operation, action string) error {
	sequence, err := latestMessageSequence(ctx, tx.Client(), conversation)
	if err != nil {
		return err
	}
	if err := tx.ContextOperation.Create().SetKey(operation).SetConversationID(conversation).SetTurnID(turn).
		SetAction(contextoperation.Action(action)).SetState(contextoperation.StateRunning).SetAfterMessageSequence(sequence).
		SetStartedAt(now()).Exec(ctx); err != nil {
		return err
	}
	return insertEvent(ctx, db, tx, conversation, turn, contextOperationEvent, "")
}

func (s *Service) startRunContextOperation(ctx context.Context, j job, action string) (string, error) {
	operation := id.New("context")
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.conversation); err != nil {
			return err
		}
		active, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), run.StateEQ(run.StateRunning)).Exist(ctx)
		if err != nil {
			return err
		}
		if !active {
			return context.Canceled
		}
		return insertContextOperation(ctx, s.DB, tx, j.conversation, j.turn, operation, action)
	})
	if err != nil {
		return "", err
	}
	return operation, nil
}

func finishContextOperation(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, operation, state string) error {
	if _, err := db.LockConversation(ctx, tx, conversation); err != nil {
		return ent.MaskNotFound(err)
	}
	count, err := tx.ContextOperation.Update().Where(contextoperation.KeyEQ(operation), contextoperation.ConversationIDEQ(conversation),
		contextoperation.StateEQ(contextoperation.StateRunning)).SetState(contextoperation.State(state)).SetFinishedAt(now()).Save(ctx)
	if err != nil || count == 0 {
		return err
	}
	return insertEvent(ctx, db, tx, conversation, "", contextOperationEvent, "")
}

func finishRunContextOperations(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn, except, state string) error {
	count, err := tx.ContextOperation.Update().Where(contextoperation.ConversationIDEQ(conversation), contextoperation.TurnIDEQ(turn),
		activeContextOperationState(), contextoperation.KeyNEQ(except)).
		SetState(contextoperation.State(state)).SetFinishedAt(now()).Save(ctx)
	if err != nil || count == 0 {
		return err
	}
	return insertEvent(ctx, db, tx, conversation, turn, contextOperationEvent, "")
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
	var source historySource
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		var err error
		selected, err = mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if selected.Kind == "clara" {
			if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
		}
		if selected.GroupID != "" {
			if _, err := readProject(ctx, tx.Client(), account, selected.GroupID); err != nil {
				return err
			}
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		source, err = readHistory(ctx, tx, conversation)
		if err != nil {
			return err
		}
		return insertContextOperation(ctx, s.DB, tx, conversation, "", operation, action)
	})
	if err != nil {
		return err
	}

	var history []model.Message
	var next prompt.Window
	if action == "fold" {
		history, err = foldedHistory(source.history)
		if err == nil && source.window.Version != 0 {
			next, err = source.window.Remap(history, prompt.FoldedAnchors(source.history))
		}
	} else {
		if selected.Temporary {
			work = relay.WithoutRequestBodyLogging(work)
		}
		history, next, err = s.compactWindow(work, selected, operation, source.history, source.window)
	}
	rewriteErr := err
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var ownsOperation bool
	err = s.DB.Write(cleanup, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(cleanup, tx, conversation); err != nil {
			return ent.MaskNotFound(err)
		}
		active, err := tx.ContextOperation.Query().Where(manualContextOperation(conversation)...).Only(cleanup)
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
			rewriteErr = installAgentHistory(cleanup, tx, conversation, source.version, history, next)
		}
		if rewriteErr != nil {
			state := "failed"
			if work.Err() != nil {
				state = "interrupted"
			}
			return pauseAfterContextOperation(cleanup, s.DB, tx, conversation, operation, state)
		}
		return finishContextOperation(cleanup, s.DB, tx, conversation, operation, "completed")
	})
	s.signal()
	if err != nil || !ownsOperation {
		return err
	}
	return rewriteErr
}

func (s *Service) compactHistory(ctx context.Context, selected *ent.Conversation, operation string, source []model.Message) ([]model.Message, error) {
	history, _, err := s.compactWindow(ctx, selected, operation, source, prompt.Window{})
	return history, err
}

func (s *Service) compactWindow(ctx context.Context, selected *ent.Conversation, operation string, source []model.Message, window prompt.Window) ([]model.Message, prompt.Window, error) {
	var next prompt.Window
	language, err := s.languageModel(ctx, selected.AccountID, selected.ModelAlias, selected.ReasoningEffort)
	if err != nil || language == nil {
		return nil, next, ErrInvalid
	}
	compactor := modelCompactor(language, s.Settings)
	compactor.Force = true
	compactor.OnRetry = func(ctx context.Context, attempt int, cause *core.ProviderError, delay time.Duration) {
		s.emitCompactionRetry(ctx, selected.ID, operation, attempt, cause, delay)
	}
	j := job{account: selected.AccountID, conversation: selected.ID, kind: string(selected.Kind)}
	refs, err := s.modelMessageReferences(ctx, j, source)
	if err != nil {
		return nil, next, err
	}
	// A saved window ends at dispatch. Include the answer appended since then
	// while replaying only the historical context visible to the summarizer.
	prior := summaryWindow(window)
	_, prior, err = prior.Prepare(source, prior.Snapshot)
	if err != nil {
		return nil, next, err
	}
	compactor.Transcript = func(history []model.Message) ([]model.Message, error) {
		messages, err := prior.Prefix(history)
		return refs.project(messages), err
	}
	compactor.AssembleCompacted = func(candidate []model.Message, anchors []int) ([]model.Message, error) {
		retainMCPSelections(source, candidate)
		if window.Version == 0 {
			return refs.project(candidate), nil
		}
		var request []model.Message
		request, next, err = (requestPrompt{}).prepareCompactedWindow(candidate, anchors, window)
		return refs.project(request), err
	}
	history, err := compactor.Fit(relay.WithModelCall(ctx), language, "", source, nil)
	if err != nil || len(history) == 0 {
		return nil, next, ErrInvalid
	}
	return history, next, nil
}

func pauseAfterContextOperation(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, operation, state string) error {
	if err := finishContextOperation(ctx, db, tx, conversation, operation, state); err != nil {
		return err
	}
	if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(true).Exec(ctx); err != nil {
		return err
	}
	return queueChanged(ctx, db, tx, conversation)
}

func (s *Service) StopContextOperation(ctx context.Context, account, conversation, operation string) error {
	var stopped bool
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := mutableConversation(ctx, s.DB, tx, account, conversation); err != nil {
			return err
		}
		active, err := tx.ContextOperation.Query().Where(manualContextOperation(conversation)...).Only(ctx)
		if ent.IsNotFound(err) || (err == nil && active.Key != operation) {
			return nil
		}
		if err != nil {
			return err
		}
		stopped = true
		return s.beginContextStop(ctx, tx, conversation, active)
	})
	if err == nil && stopped {
		s.cancelStoppingContext(conversation, operation)
	}
	return err
}

func (s *Service) beginContextStop(ctx context.Context, tx *ent.Tx, conversation string, active *ent.ContextOperation) error {
	if active.State == contextoperation.StateStopping {
		return nil
	}
	if err := tx.ContextOperation.UpdateOneID(active.ID).SetState(contextoperation.StateStopping).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(true).Exec(ctx); err != nil {
		return err
	}
	if err := queueChanged(ctx, s.DB, tx, conversation); err != nil {
		return err
	}
	return insertEvent(ctx, s.DB, tx, conversation, "", contextOperationEvent, "")
}

func (s *Service) cancelStoppingContext(conversation, operation string) {
	s.mu.Lock()
	s.stoppingContexts[operation] = conversation
	cancel := s.contextCancels[operation]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	} else {
		s.settleStoppingContext(conversation, operation)
	}
}

func (s *Service) settleStoppingContext(conversation, operation string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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
	s.signal()
}

func (s *Service) finishStoppingContext(ctx context.Context, tx *ent.Tx, conversation, operation string) error {
	count, err := tx.ContextOperation.Update().Where(contextoperation.KeyEQ(operation), contextoperation.ConversationIDEQ(conversation),
		contextoperation.TurnIDEQ(""), contextoperation.StateEQ(contextoperation.StateStopping)).SetState(contextoperation.StateStopped).SetFinishedAt(now()).Save(ctx)
	if err != nil || count == 0 {
		return err
	}
	return insertEvent(ctx, s.DB, tx, conversation, "", contextOperationEvent, "")
}

func (s *Service) RecoverContextOperations(ctx context.Context) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		items, err := tx.ContextOperation.Query().Where(contextoperation.TurnIDEQ(""), activeContextOperationState()).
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
			s.settleStoppingContext(conversation, operation)
		}
		s.contextWorkers.Done()
	}, nil
}

func (s *Service) cancelContextWork(operation string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel := s.contextCancels[operation]; cancel != nil {
		cancel()
	}
}

func (s *Service) closeContextWork() {
	s.mu.Lock()
	s.contextClosing = true
	for _, entry := range s.summaries {
		select {
		case <-entry.work.Done():
			// The release worker can still checkpoint this completed result.
		default:
			entry.work.Close()
		}
	}
	for _, cancel := range s.contextCancels {
		cancel()
	}
	s.mu.Unlock()
	s.contextWorkers.Wait()
}
