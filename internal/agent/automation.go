package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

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
	rows, err := s.DB.QueryContext(ctx, "SELECT id,title,expression,prompt,next_at,enabled FROM automations WHERE account_id=? ORDER BY title,id", account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Automation
	for rows.Next() {
		var value Automation
		if err := rows.Scan(&value.ID, &value.Title, &value.Expression, &value.Prompt, &value.Next, &value.Enabled); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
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
		_, err = s.DB.ExecContext(ctx, "INSERT INTO automations VALUES(?,?,?,?,?,?,?)", value.ID, account, value.Title, value.Expression, value.Prompt, value.Next, flag(value.Enabled))
	} else {
		var result sql.Result
		result, err = s.DB.ExecContext(ctx, "UPDATE automations SET title=?,expression=?,prompt=?,next_at=?,enabled=? WHERE id=? AND account_id=?",
			value.Title, value.Expression, value.Prompt, value.Next, flag(value.Enabled), value.ID, account)
		if err == nil {
			var count int64
			count, err = result.RowsAffected()
			if err == nil && count == 0 {
				err = sql.ErrNoRows
			}
		}
	}
	return value, err
}

func (s *Service) DeleteAutomation(ctx context.Context, account, key string) error {
	_, err := s.DB.ExecContext(ctx, "DELETE FROM automations WHERE id=? AND account_id=?", key, account)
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
		rows, err := tx.QueryContext(ctx, "SELECT id,account_id,expression,prompt,next_at FROM automations WHERE enabled=1 AND next_at<=? LIMIT 64", now())
		if err != nil {
			return err
		}
		type due struct {
			key, account, expression, prompt string
			next                             int64
		}
		var jobs []due
		for rows.Next() {
			var j due
			if err := rows.Scan(&j.key, &j.account, &j.expression, &j.prompt, &j.next); err != nil {
				rows.Close()
				return err
			}
			jobs = append(jobs, j)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, j := range jobs {
			schedule, err := cronParser.Parse(j.expression)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO automation_runs(id,automation_id,account_id,prompt,scheduled_at) VALUES(?,?,?,?,?)",
				id.New("scheduled"), j.key, j.account, j.prompt, j.next); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE automations SET next_at=? WHERE id=?", schedule.Next(time.Now().UTC()).UnixMilli(), j.key); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT id,account_id,prompt FROM automation_runs WHERE delivered=0 ORDER BY scheduled_at LIMIT 64")
	if err != nil {
		return err
	}
	type pending struct{ id, account, prompt string }
	var queue []pending
	for rows.Next() {
		var item pending
		if err := rows.Scan(&item.id, &item.account, &item.prompt); err != nil {
			rows.Close()
			return err
		}
		queue = append(queue, item)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, item := range queue {
		clara, err := s.Create(ctx, item.account, "", true)
		if err != nil {
			return err
		}
		if _, err := s.Send(ctx, item.account, clara.ID, item.prompt, "", item.id, "automation"); err != nil {
			if errors.Is(err, ErrBusy) || errors.Is(err, ErrTokenQuota) || errors.Is(err, ErrConfirmation) {
				continue
			}
			return err
		}
		if _, err := s.DB.ExecContext(ctx, "UPDATE automation_runs SET delivered=1 WHERE id=?", item.id); err != nil {
			return err
		}
	}
	return nil
}
