package agent

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"clara-cloud/ent"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/goal"
	"clara-cloud/ent/run"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db/entstore"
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

func goalValue(row *ent.Goal) Goal {
	return Goal{
		ID: row.ID, Objective: row.Objective, State: row.State, Summary: row.Summary,
		TurnBudget: row.TurnBudget, TurnsUsed: row.TurnsUsed, TokenBudget: row.TokenBudget, TokensUsed: row.TokensUsed,
	}
}

func (s *Service) Goal(ctx context.Context, account, conversationID string) (Goal, error) {
	row, err := s.DB.Goal.Query().Where(goal.ConversationIDEQ(conversationID),
		goal.HasConversationWith(conversation.AccountIDEQ(account), conversation.KindEQ(conversation.KindOrdinary))).Only(ctx)
	if err != nil {
		return Goal{}, err
	}
	return goalValue(row), nil
}

func (s *Service) SetGoal(ctx context.Context, account, conversation, action, objective string, turns, tokens int64) (Goal, error) {
	var result Goal
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		item, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		switch {
		case item.Kind != "ordinary":
			return ErrNotOrdinary
		case item.Temporary:
			return ErrTemporaryConversation
		case item.Archived:
			return ErrArchived
		}

		row, err := tx.Goal.Query().Where(goal.ConversationIDEQ(conversation)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if action == "start" {
			objective = strings.TrimSpace(objective)
			if objective == "" || len(objective) > 8192 || turns < 0 || turns > 100 || tokens < 0 {
				return ErrInvalid
			}
			if turns == 0 {
				turns = 5
			}
			if row != nil {
				if row.State == "active" || row.State == "paused" {
					return ErrBusy
				}
				if err := tx.Goal.DeleteOneID(row.ID).Exec(ctx); err != nil {
					return err
				}
			}
			row, err = tx.Goal.Create().SetID(id.New("goal")).SetConversationID(conversation).
				SetObjective(objective).SetState("active").SetTurnBudget(turns).SetTokenBudget(tokens).Save(ctx)
		} else {
			if row == nil {
				return ErrInvalid
			}
			change := tx.Goal.UpdateOneID(row.ID)
			switch {
			case action == "pause" && row.State == "active":
				change.SetState("paused")
			case action == "resume" && (row.State == "paused" || row.State == "blocked"):
				change.SetState("active").SetSummary("").SetLastTurn("")
			case action == "stop" && (row.State == "active" || row.State == "paused" || row.State == "blocked"):
				change.SetState("stopped")
			default:
				return ErrInvalid
			}
			row, err = change.Save(ctx)
		}
		if err != nil {
			return err
		}
		result = goalValue(row)
		return appendGoalChange(ctx, s.DB, tx, conversation)
	})
	return result, err
}

func appendGoalChange(ctx context.Context, store *entstore.Store, tx *ent.Tx, conversation string) error {
	_, err := store.AppendTimeline(ctx, tx, entstore.TimelineEvent{
		ConversationID: conversation, Kind: "goal.changed", CreatedAt: now(),
	})
	return err
}

func (s *Service) tickGoals(ctx context.Context) error {
	rows, err := s.DB.Goal.Query().Where(goal.StateEQ("active"), goal.HasConversationWith(
		conversation.KindEQ(conversation.KindOrdinary), conversation.ArchivedEQ(false),
		conversation.LockedEQ(false), conversation.PausedEQ(false),
		conversation.Not(conversation.HasRunsWith(run.StateIn(run.StateQueued, run.StateRunning))),
	)).Limit(64).WithConversation().All(entstore.WithoutDebugLogging(ctx))
	if err != nil {
		return err
	}
	for _, row := range rows {
		var previous run.State
		if row.LastTurn != "" {
			last, err := s.DB.Run.Get(ctx, row.LastTurn)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if last != nil {
				previous = last.State
			}
		}
		var state string
		switch {
		case previous != "" && previous != run.StateCompleted:
			state = "paused"
		case row.TurnsUsed >= row.TurnBudget || (row.TokenBudget > 0 && row.TokensUsed >= row.TokenBudget):
			state = "budget_exhausted"
		default:
			key := row.ID + ":" + strconv.FormatInt(row.TurnsUsed, 10)
			if _, err := s.Send(ctx, row.Edges.Conversation.AccountID, row.ConversationID, "持续目标："+row.Objective, "", key, "goal"); err != nil &&
				!errors.Is(err, ErrBusy) && !errors.Is(err, ErrTokenQuota) && !errors.Is(err, ErrConfirmation) && !errors.Is(err, ErrLocked) {
				return err
			}
			continue
		}
		if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			chat, err := s.DB.LockConversation(ctx, tx, row.ConversationID)
			if ent.IsNotFound(err) {
				return nil
			}
			if err != nil || chat.Locked {
				return err
			}
			count, err := tx.Goal.Update().Where(goal.IDEQ(row.ID), goal.StateEQ("active"),
				goal.LastTurnEQ(row.LastTurn), goal.TurnsUsedEQ(row.TurnsUsed)).SetState(state).Save(ctx)
			if err != nil || count == 0 {
				return err
			}
			return appendGoalChange(ctx, s.DB, tx, row.ConversationID)
		}); err != nil {
			return err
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
			err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				if _, err := lockOwnedConversation(ctx, s.DB, tx, j.account, j.conversation); err != nil {
					return err
				}
				count, err := tx.Goal.Update().Where(goal.ConversationIDEQ(j.conversation), goal.StateEQ("active")).
					SetState(in.Status).SetSummary(in.Summary).Save(ctx)
				if err != nil {
					return err
				}
				if count == 0 {
					return ErrInvalid
				}
				return appendGoalChange(ctx, s.DB, tx, j.conversation)
			})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.TextResult("Goal " + in.Status), nil
		})
	return []tool.Tool{read, update}
}

func chargeGoal(ctx context.Context, store *entstore.Store, tx *ent.Tx, conversation string, usage model.Usage) error {
	count := usage.TotalTokens
	if count <= 0 {
		count = usage.InputTokens + usage.OutputTokens
	}
	if count <= 0 {
		return nil
	}
	if _, err := store.LockConversation(ctx, tx, conversation); err != nil {
		return err
	}
	changed, err := tx.Goal.Update().Where(goal.ConversationIDEQ(conversation), goal.StateEQ("active")).AddTokensUsed(count).Save(ctx)
	if err != nil || changed == 0 {
		return err
	}
	return appendGoalChange(ctx, store, tx, conversation)
}
