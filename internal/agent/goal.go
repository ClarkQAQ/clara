package agent

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

type Goal struct {
	ID, Objective, State, Summary                  string
	TurnBudget, TurnsUsed, TokenBudget, TokensUsed int64
}

func scanGoal(row interface{ Scan(...any) error }) (Goal, error) {
	var value Goal
	err := row.Scan(&value.ID, &value.Objective, &value.State, &value.Summary, &value.TurnBudget, &value.TurnsUsed, &value.TokenBudget, &value.TokensUsed)
	return value, err
}

func (s *Service) Goal(ctx context.Context, account, conversation string) (Goal, error) {
	return scanGoal(s.DB.QueryRowContext(ctx, `SELECT g.id,g.objective,g.state,g.summary,g.turn_budget,g.turns_used,g.token_budget,g.tokens_used
	FROM goals g JOIN conversations c ON c.id=g.conversation_id WHERE c.account_id=? AND c.id=?`, account, conversation))
}

func (s *Service) SetGoal(ctx context.Context, account, conversation, action, objective string, turns, tokens int64) (Goal, error) {
	item, err := s.Get(ctx, account, conversation)
	if err != nil {
		return Goal{}, err
	}
	if item.Archived != 0 {
		return Goal{}, ErrArchived
	}
	switch action {
	case "start":
		objective = strings.TrimSpace(objective)
		if objective == "" || len(objective) > 8192 || turns < 0 || turns > 100 || tokens < 0 {
			return Goal{}, ErrInvalid
		}
		if turns == 0 {
			turns = 5
		}
		result, err := s.DB.ExecContext(ctx, `INSERT INTO goals(id,conversation_id,objective,state,turn_budget,token_budget) VALUES(?,?,?,'active',?,?)
		ON CONFLICT(conversation_id) DO UPDATE SET id=excluded.id,objective=excluded.objective,state='active',summary='',turn_budget=excluded.turn_budget,
		turns_used=0,token_budget=excluded.token_budget,tokens_used=0,last_turn='' WHERE goals.state NOT IN ('active','paused')`, id.New("goal"), conversation, objective, turns, tokens)
		if err != nil {
			return Goal{}, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return Goal{}, err
		}
		if n == 0 {
			return Goal{}, ErrBusy
		}
	case "pause", "resume", "stop":
		statement := "UPDATE goals SET state='paused' WHERE conversation_id=? AND state='active'"
		if action == "resume" {
			statement = "UPDATE goals SET state='active',summary='',last_turn='' WHERE conversation_id=? AND state IN ('paused','blocked')"
		}
		if action == "stop" {
			statement = "UPDATE goals SET state='stopped' WHERE conversation_id=? AND state IN ('active','paused','blocked')"
		}
		result, err := s.DB.ExecContext(ctx, statement, conversation)
		if err != nil {
			return Goal{}, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return Goal{}, err
		}
		if n == 0 {
			return Goal{}, ErrInvalid
		}
	default:
		return Goal{}, ErrInvalid
	}
	return s.Goal(ctx, account, conversation)
}

func (s *Service) tickGoals(ctx context.Context) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT g.id,c.account_id,c.id,g.objective,g.turns_used,g.turn_budget,g.tokens_used,g.token_budget,
	coalesce(t.state,'') FROM goals g JOIN conversations c ON c.id=g.conversation_id LEFT JOIN turns t ON t.id=g.last_turn
	WHERE g.state='active' AND c.archived=0 AND c.paused=0 AND NOT EXISTS
	(SELECT 1 FROM turns WHERE conversation_id=c.id AND state IN ('queued','running')) LIMIT 64`)
	if err != nil {
		return err
	}
	type goalJob struct {
		id, account, conversation, objective, previous string
		used, turns, tokens, budget                    int64
	}
	var jobs []goalJob
	for rows.Next() {
		var j goalJob
		if err := rows.Scan(&j.id, &j.account, &j.conversation, &j.objective, &j.used, &j.turns, &j.tokens, &j.budget, &j.previous); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, j)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, j := range jobs {
		switch {
		case j.previous != "" && j.previous != "completed":
			if _, err := s.DB.ExecContext(ctx, "UPDATE goals SET state='paused' WHERE id=? AND state='active'", j.id); err != nil {
				return err
			}
		case j.used >= j.turns || (j.budget > 0 && j.tokens >= j.budget):
			if _, err := s.DB.ExecContext(ctx, "UPDATE goals SET state='budget_exhausted' WHERE id=? AND state='active'", j.id); err != nil {
				return err
			}
		default:
			key := j.id + ":" + strconv.FormatInt(j.used, 10)
			if _, err := s.Send(ctx, j.account, j.conversation, "持续目标："+j.objective, "", key, "goal"); err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrTokenQuota) && !errors.Is(err, ErrConfirmation) {
				return err
			}
		}
	}
	return nil
}

func (s *Service) goalTools(j job) []tool.Tool {
	read := tool.Func(tool.Definition{Name: "get_goal", Description: "Read the persistent objective for this conversation.", Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true},
		func(ctx context.Context, _ struct{}) (tool.Result, error) {
			value, err := s.Goal(ctx, j.account, j.conversation)
			if err != nil {
				return tool.Result{}, err
			}
			return resultJSON(value)
		})
	update := tool.Func(tool.Definition{Name: "update_goal", Description: "Mark the current goal completed or blocked with a concrete summary.", Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Status  string `json:"status" enum:"completed,blocked"`
			Summary string `json:"summary"`
		}) (tool.Result, error) {
			if strings.TrimSpace(in.Summary) == "" || len(in.Summary) > 4096 || (in.Status != "completed" && in.Status != "blocked") {
				return tool.Result{}, ErrInvalid
			}
			result, err := s.DB.ExecContext(ctx, "UPDATE goals SET state=?,summary=? WHERE conversation_id=? AND state='active'", in.Status, in.Summary, j.conversation)
			if err != nil {
				return tool.Result{}, err
			}
			n, err := result.RowsAffected()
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

func chargeGoal(ctx context.Context, tx executor, conversation string, usage model.Usage) error {
	count := usage.TotalTokens
	if count <= 0 {
		count = usage.InputTokens + usage.OutputTokens
	}
	if count <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, "UPDATE goals SET tokens_used=tokens_used+? WHERE conversation_id=? AND state='active'", count, conversation)
	return err
}
