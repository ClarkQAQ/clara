package agent

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"clara-cloud/internal/db/query"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
	"clara-code/pkg/util/id"
)

const contextOperationEvent = "context.operation"

func contextOperationRunning(ctx context.Context, q *query.Queries, conversation string) (bool, error) {
	active, err := q.ActiveContextOperation(ctx, conversation)
	return active != 0, err
}

func insertContextOperation(ctx context.Context, tx *sql.Tx, conversation, turn, operation, action string) error {
	err := query.New(tx).InsertContextOperation(ctx, query.InsertContextOperationParams{
		ID: operation, ConversationID: conversation, TurnID: turn, Action: action, StartedAt: now(),
	})
	if err != nil {
		return err
	}
	return insertEvent(ctx, tx, conversation, turn, contextOperationEvent, "")
}

func (s *Service) startRunContextOperation(ctx context.Context, j job, action string) (string, error) {
	operation := id.New("context")
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		run, err := query.New(tx).AgentRunForStart(ctx, j.turn)
		if err != nil {
			return err
		}
		if run.State != "running" {
			return context.Canceled
		}
		return insertContextOperation(ctx, tx, j.conversation, j.turn, operation, action)
	})
	if err != nil {
		return "", err
	}
	return operation, nil
}

func finishContextOperation(ctx context.Context, tx *sql.Tx, conversation, operation, state string) error {
	count, err := query.New(tx).FinishContextOperation(ctx, query.FinishContextOperationParams{
		ID: operation, ConversationID: conversation, State: state, FinishedAt: now(),
	})
	if err != nil || count == 0 {
		return err
	}
	return insertEvent(ctx, tx, conversation, "", contextOperationEvent, "")
}

func finishRunContextOperations(ctx context.Context, tx *sql.Tx, conversation, turn, except, state string) error {
	count, err := query.New(tx).FinishRunContextOperations(ctx, query.FinishRunContextOperationsParams{
		ConversationID: conversation, TurnID: turn, ExceptID: except, State: state, FinishedAt: now(),
	})
	if err != nil || count == 0 {
		return err
	}
	return insertEvent(ctx, tx, conversation, turn, contextOperationEvent, "")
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

	var selected query.Conversation
	var source historySource
	err = s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		var err error
		selected, err = mutableConversation(ctx, query.New(tx), account, conversation)
		if err != nil {
			return err
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		source, err = readHistory(ctx, tx, conversation)
		if err != nil {
			return err
		}
		return insertContextOperation(ctx, tx, conversation, "", operation, action)
	})
	if err != nil {
		return err
	}

	var history []model.Message
	if action == "fold" {
		history, err = foldedHistory(source.history)
	} else {
		if selected.Temporary != 0 {
			work = relay.WithoutRequestBodyLogging(work)
		}
		history, err = s.compactHistory(work, selected, source.history)
	}
	rewriteErr := err
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var ownsOperation bool
	err = s.DB.Transaction(cleanup, func(tx *sql.Tx) error {
		active, err := query.New(tx).ActiveManualContextOperation(cleanup, conversation)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && active != operation) {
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
			rewriteErr = replaceAgentHistory(cleanup, tx, conversation, source.version, history)
		}
		if rewriteErr != nil {
			state := "failed"
			if work.Err() != nil {
				state = "interrupted"
			}
			return pauseAfterContextOperation(cleanup, tx, conversation, operation, state)
		}
		return finishContextOperation(cleanup, tx, conversation, operation, "completed")
	})
	s.signal()
	if err != nil || !ownsOperation {
		return err
	}
	return rewriteErr
}

func (s *Service) compactHistory(ctx context.Context, selected query.Conversation, source []model.Message) ([]model.Message, error) {
	language, err := s.languageModel(ctx, selected.AccountID, selected.ModelAlias, selected.ReasoningEffort)
	if err != nil || language == nil {
		return nil, ErrInvalid
	}
	compactor := modelCompactor(language)
	compactor.Force = true
	history, err := compactor.Fit(ctx, language, "", source, nil)
	if err != nil || len(history) == 0 {
		return nil, ErrInvalid
	}
	return history, nil
}

func pauseAfterContextOperation(ctx context.Context, tx *sql.Tx, conversation, operation, state string) error {
	if err := finishContextOperation(ctx, tx, conversation, operation, state); err != nil {
		return err
	}
	if err := query.New(tx).PauseAgentQueue(ctx, conversation); err != nil {
		return err
	}
	return queueChanged(ctx, tx, conversation)
}

func (s *Service) StopContextOperation(ctx context.Context, account, conversation, operation string) error {
	var stopped bool
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if _, err := mutableConversation(ctx, q, account, conversation); err != nil {
			return err
		}
		active, err := q.ActiveManualContextOperation(ctx, conversation)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && active != operation) {
			return nil
		}
		if err != nil {
			return err
		}
		stopped = true
		return pauseAfterContextOperation(ctx, tx, conversation, operation, "stopped")
	})
	if err == nil && stopped {
		s.cancelContextWork(operation)
	}
	return err
}

func (s *Service) RecoverContextOperations(ctx context.Context) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		items, err := query.New(tx).UnfinishedManualContextOperations(ctx)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := pauseAfterContextOperation(ctx, tx, item.ConversationID, item.ID, "interrupted"); err != nil {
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
		s.mu.Unlock()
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
	for _, cancel := range s.contextCancels {
		cancel()
	}
	s.mu.Unlock()
	s.contextWorkers.Wait()
}
