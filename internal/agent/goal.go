package agent

import (
	"context"

	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/goal"
)

type Goal struct {
	ID, Objective, State, Summary                  string
	TurnBudget, TurnsUsed, TokenBudget, TokensUsed int64
}

func (s *Service) Goal(ctx context.Context, account, conversationID string) (Goal, error) {
	row, err := s.DB.Goal.Query().Where(goal.ConversationIDEQ(conversationID),
		goal.HasConversationWith(conversation.AccountIDEQ(account), conversation.KindEQ(conversation.KindOrdinary))).Only(ctx)
	if err != nil {
		return Goal{}, err
	}
	return Goal{
		ID: row.ID, Objective: row.Objective, State: row.State, Summary: row.Summary,
		TurnBudget: row.TurnBudget, TurnsUsed: row.TurnsUsed, TokenBudget: row.TokenBudget, TokensUsed: row.TokensUsed,
	}, nil
}
