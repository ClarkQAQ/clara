package agent

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

var (
	getGoalDescription    = prompts.MustRender("tool-get_goal", nil)
	updateGoalDescription = prompts.MustRender("tool-update_goal", nil)
)

type Goal struct {
	ID, Objective, State, Summary                  string
	TurnBudget, TurnsUsed, TokenBudget, TokensUsed int64
}

func (s *Service) Goal(ctx context.Context, account, conversation string) (Goal, error) {
	row, err := s.DB.Q.AgentGoal(ctx, query.AgentGoalParams{AccountID: account, ID: conversation})
	return Goal(row), err
}

func (s *Service) SetGoal(ctx context.Context, account, conversation, action, objective string, turns, tokens int64) (Goal, error) {
	var result Goal
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		item, err := mutableConversation(ctx, q, account, conversation)
		if err != nil {
			return err
		}
		if item.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if item.Temporary != 0 {
			return ErrTemporaryConversation
		}
		if item.Archived != 0 {
			return ErrArchived
		}
		var n int64
		switch action {
		case "start":
			objective = strings.TrimSpace(objective)
			if objective == "" || len(objective) > 8192 || turns < 0 || turns > 100 || tokens < 0 {
				return ErrInvalid
			}
			if turns == 0 {
				turns = 5
			}
			n, err = q.InsertAgentGoal(ctx, query.InsertAgentGoalParams{ID: id.New("goal"), ConversationID: conversation, Objective: objective, TurnBudget: turns, TokenBudget: tokens})
		case "pause":
			n, err = q.PauseAgentGoal(ctx, conversation)
		case "resume":
			n, err = q.ResumeAgentGoal(ctx, conversation)
		case "stop":
			n, err = q.StopAgentGoal(ctx, conversation)
		default:
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		if n == 0 {
			if action == "start" {
				return ErrBusy
			}
			return ErrInvalid
		}
		row, err := q.AgentGoal(ctx, query.AgentGoalParams{AccountID: account, ID: conversation})
		result = Goal(row)
		return err
	})
	return result, err
}

func (s *Service) tickGoals(ctx context.Context) error {
	rows, err := s.DB.Q.AgentPendingGoals(ctx)
	if err != nil {
		return err
	}
	for _, j := range rows {
		switch {
		case j.PreviousState != "" && j.PreviousState != "completed":
			if err := s.DB.Q.PauseAgentGoalAtTick(ctx, j.ID); err != nil {
				return err
			}
		case j.TurnsUsed >= j.TurnBudget || (j.TokenBudget > 0 && j.TokensUsed >= j.TokenBudget):
			if err := s.DB.Q.ExhaustAgentGoal(ctx, j.ID); err != nil {
				return err
			}
		default:
			key := j.ID + ":" + strconv.FormatInt(j.TurnsUsed, 10)
			if _, err := s.Send(ctx, j.AccountID, j.ConversationID, "持续目标："+j.Objective, "", key, "goal"); err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrTokenQuota) && !errors.Is(err, ErrConfirmation) && !errors.Is(err, ErrLocked) {
				return err
			}
		}
	}
	return nil
}

func (s *Service) goalTools(j job) []tool.Tool {
	read := tool.Func(tool.Definition{Name: "get_goal", Description: getGoalDescription, Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true},
		func(ctx context.Context, _ struct{}) (tool.Result, error) {
			value, err := s.Goal(ctx, j.account, j.conversation)
			if err != nil {
				return tool.Result{}, err
			}
			return resultJSON(value)
		})
	update := tool.Func(tool.Definition{Name: "update_goal", Description: updateGoalDescription, Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Status  string `json:"status" enum:"completed,blocked"`
			Summary string `json:"summary"`
		}) (tool.Result, error) {
			if strings.TrimSpace(in.Summary) == "" || len(in.Summary) > 4096 || (in.Status != "completed" && in.Status != "blocked") {
				return tool.Result{}, ErrInvalid
			}
			n, err := s.DB.Q.UpdateAgentGoalStatus(ctx, query.UpdateAgentGoalStatusParams{State: in.Status, Summary: in.Summary, ConversationID: j.conversation})
			if err != nil {
				return tool.Result{}, err
			}
			if n == 0 {
				return tool.Result{}, ErrInvalid
			}
			return tool.TextResult("Goal " + in.Status), nil
		})
	return []tool.Tool{read, update}
}

func chargeGoal(ctx context.Context, tx query.DBTX, conversation string, usage model.Usage) error {
	count := usage.TotalTokens
	if count <= 0 {
		count = usage.InputTokens + usage.OutputTokens
	}
	if count <= 0 {
		return nil
	}
	return query.New(tx).ChargeAgentGoal(ctx, query.ChargeAgentGoalParams{TokensUsed: count, ConversationID: conversation})
}
