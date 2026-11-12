package agent

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"clara-cloud/internal/db/query"
)

var ErrTemporaryConversation = errors.New("请先将临时聊天保存到历史记录")

const temporaryConversationIdleLimit = 24 * time.Hour

func (s *Service) CreateTemporaryConversation(ctx context.Context, account, title, request string) (query.Conversation, error) {
	return s.createConversation(ctx, account, title, false, "", request, true, ModelSelection{})
}

func (s *Service) SaveTemporaryConversation(ctx context.Context, account, id string) (query.Conversation, error) {
	if id == "" {
		return query.Conversation{}, ErrInvalid
	}
	var saved query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		value, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: id})
		if err != nil {
			return err
		}
		if value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if value.Temporary == 0 {
			saved = value
			return nil
		}
		saved, err = q.SaveTemporaryConversation(ctx, query.SaveTemporaryConversationParams{
			ID: id, AccountID: account, UpdatedAt: now(),
		})
		return err
	})
	return saved, err
}

func (s *Service) DiscardTemporaryConversation(ctx context.Context, account, id string) error {
	if id == "" {
		return ErrInvalid
	}
	var turn, operation string
	var deleted bool
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		value, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil || value.Temporary == 0 {
			return err
		}
		turn, err = q.AgentActiveRun(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		operation, err = q.ActiveManualContextOperation(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := q.DeleteAgentConversation(ctx, id); err != nil {
			return err
		}
		deleted = true
		return nil
	})
	if err == nil && deleted {
		s.cancelConversationTitle(id)
	}
	if err == nil && turn != "" {
		s.cancelTemporaryTurns([]string{turn})
	}
	if err == nil && operation != "" {
		s.cancelContextWork(operation)
	}
	return err
}

func (s *Service) PruneTemporaryConversations(ctx context.Context) error {
	var turns []string
	var deleted []string
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		rows, err := q.IdleTemporaryConversations(ctx, now()-temporaryConversationIdleLimit.Milliseconds())
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := q.DeleteAgentConversation(ctx, row.ID); err != nil {
				return err
			}
			deleted = append(deleted, row.ID)
			if row.TurnID != "" {
				turns = append(turns, row.TurnID)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range deleted {
		s.cancelConversationTitle(id)
	}
	if len(turns) != 0 {
		s.cancelTemporaryTurns(turns)
	}
	return nil
}

func (s *Service) cancelTemporaryTurns(turns []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, turn := range turns {
		if cancel := s.active[turn]; cancel != nil {
			cancel()
		}
	}
}
