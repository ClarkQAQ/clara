package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"clara-cloud/internal/db/query"
	"clara-code/pkg/util/id"
	"github.com/robfig/cron/v3"
)

type Automation struct {
	ID, Title, Expression, Prompt string
	Next                          int64
	Enabled                       bool
}

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

func (s *Service) ListAutomations(ctx context.Context, account string) ([]Automation, error) {
	rows, err := s.DB.Q.AgentAutomations(ctx, account)
	if err != nil {
		return nil, err
	}
	var out []Automation
	for _, row := range rows {
		out = append(out, Automation{
			ID: row.ID, Title: row.Title, Expression: row.Expression,
			Prompt: row.Prompt, Next: row.NextAt, Enabled: row.Enabled != 0,
		})
	}
	return out, nil
}

func (s *Service) PutAutomation(ctx context.Context, account string, value Automation) (Automation, error) {
	value.Title = strings.TrimSpace(value.Title)
	value.Prompt = strings.TrimSpace(value.Prompt)
	if value.Title == "" || len(value.Title) > 320 || value.Prompt == "" || len(value.Prompt) > 16000 || len(value.Expression) > 120 {
		return Automation{}, ErrInvalid
	}
	schedule, err := cronParser.Parse(value.Expression)
	if err != nil {
		return Automation{}, fmt.Errorf("%w: invalid five-field cron expression", ErrInvalid)
	}
	value.Next = schedule.Next(time.Now().UTC()).UnixMilli()
	if value.ID == "" {
		value.ID = id.New("automation")
		err = s.DB.Q.InsertAgentAutomation(ctx, query.InsertAgentAutomationParams{
			ID: value.ID, AccountID: account, Title: value.Title,
			Expression: value.Expression, Prompt: value.Prompt, NextAt: value.Next,
			Enabled: flag(value.Enabled),
		})
	} else {
		var count int64
		count, err = s.DB.Q.UpdateAgentAutomation(ctx, query.UpdateAgentAutomationParams{
			Title: value.Title, Expression: value.Expression, Prompt: value.Prompt,
			NextAt: value.Next, Enabled: flag(value.Enabled), ID: value.ID,
			AccountID: account,
		})
		if err == nil && count == 0 {
			err = sql.ErrNoRows
		}
	}
	return value, err
}

func (s *Service) DeleteAutomation(ctx context.Context, account, key string) error {
	_, err := s.DB.Q.DeleteAgentAutomation(ctx, query.DeleteAgentAutomationParams{ID: key, AccountID: account})
	return err
}

func (s *Service) RunAutomations(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := errors.Join(s.tickAutomations(ctx), s.tickGoals(ctx)); err != nil && ctx.Err() == nil {
			s.Log.Error("automation poll failed", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) tickAutomations(ctx context.Context) error {
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		rows, err := query.New(tx).DueAgentAutomations(ctx, now())
		if err != nil {
			return err
		}
		for _, j := range rows {
			schedule, err := cronParser.Parse(j.Expression)
			if err != nil {
				return err
			}
			if err := query.New(tx).InsertAgentAutomationRun(ctx, query.InsertAgentAutomationRunParams{ID: id.New("scheduled"), AutomationID: j.ID, AccountID: j.AccountID, Prompt: j.Prompt, ScheduledAt: j.NextAt}); err != nil {
				return err
			}
			if err := query.New(tx).AdvanceAgentAutomation(ctx, query.AdvanceAgentAutomationParams{NextAt: schedule.Next(time.Now().UTC()).UnixMilli(), ID: j.ID}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	rows, err := s.DB.Q.UndeliveredAgentAutomationRuns(ctx)
	if err != nil {
		return err
	}
	for _, item := range rows {
		clara, err := s.Create(ctx, item.AccountID, "", true)
		if err != nil {
			return err
		}
		if _, err := s.Send(ctx, item.AccountID, clara.ID, item.Prompt, "", item.ID, "automation"); err != nil {
			if errors.Is(err, ErrBusy) || errors.Is(err, ErrTokenQuota) || errors.Is(err, ErrConfirmation) {
				continue
			}
			return err
		}
		if err := s.DB.Q.DeliverAgentAutomationRun(ctx, item.ID); err != nil {
			return err
		}
	}
	return nil
}
