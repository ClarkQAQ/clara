package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/logging"
	"clara-code/pkg/util/id"
	"github.com/robfig/cron/v3"
)

const (
	AutomationCron  = "cron"
	AutomationInbox = "inbox"
	AutomationIMAP  = "imap"
)

type Automation struct {
	ID, Kind, Title, Expression, Prompt string
	Next                                int64
	Enabled                             bool
	IMAPHost, IMAPUsername, IMAPMailbox string
	IMAPPort                            int
	IMAPHasPassword                     bool
	IMAPLastCheckedAt                   int64
	IMAPError                           string
}

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

var (
	errAutomationAccountInactive = errors.New("automation account inactive")
	ErrAutomationRunRequiresCron = errors.New("仅定时任务支持立即运行")
)

func automationFromRow(row query.Automation) Automation {
	return Automation{
		ID: row.ID, Kind: row.Kind, Title: row.Title, Expression: row.Expression,
		Prompt: row.Prompt, Next: row.NextAt, Enabled: row.Enabled != 0,
		IMAPHost: row.ImapHost, IMAPPort: int(row.ImapPort), IMAPUsername: row.ImapUsername,
		IMAPMailbox: row.ImapMailbox, IMAPHasPassword: len(row.ImapPassword) != 0,
		IMAPLastCheckedAt: row.ImapLastCheckedAt, IMAPError: row.ImapError,
	}
}

func (s *Service) ListAutomations(ctx context.Context, account string) ([]Automation, error) {
	rows, err := s.DB.Q.AgentAutomations(ctx, account)
	if err != nil {
		return nil, err
	}
	out := make([]Automation, 0, len(rows))
	for _, row := range rows {
		out = append(out, automationFromRow(row))
	}
	return out, nil
}

func (s *Service) PutAutomation(ctx context.Context, account string, value Automation) (Automation, error) {
	saved, _, err := s.PutAutomationWithCredentials(ctx, account, value, "")
	return saved, err
}

func (s *Service) PutAutomationWithCredentials(ctx context.Context, account string, value Automation, password string) (Automation, string, error) {
	if err := value.validate(password); err != nil {
		return Automation{}, "", err
	}
	var saved query.Automation
	inboxToken := automationInboxToken{digest: []byte{}, ciphertext: []byte{}}
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if value.ID == "" {
			value.ID = id.New("automation")
			var err error
			credential := []byte{}
			switch value.Kind {
			case AutomationInbox:
				inboxToken, err = s.newAutomationInboxToken(value.ID)
			case AutomationIMAP:
				if password == "" {
					return fmt.Errorf("%w：请输入 IMAP 密码", ErrInvalid)
				}
				credential, err = s.AutomationSecrets.SealText(automationIMAPScope(value.ID), password)
			}
			if err != nil {
				return err
			}
			saved, err = q.InsertAgentAutomation(ctx, query.InsertAgentAutomationParams{
				ID: value.ID, AccountID: account, Kind: value.Kind, Title: value.Title,
				Expression: value.Expression, Prompt: value.Prompt, NextAt: value.Next, Enabled: flag(value.Enabled),
				InboxTokenHash: inboxToken.digest, InboxTokenCiphertext: inboxToken.ciphertext,
				ImapHost: value.IMAPHost, ImapPort: int64(value.IMAPPort),
				ImapUsername: value.IMAPUsername, ImapMailbox: value.IMAPMailbox, ImapPassword: credential,
			})
			return err
		}
		previous, err := q.AgentAutomation(ctx, query.AgentAutomationParams{ID: value.ID, AccountID: account})
		if err != nil {
			return err
		}
		if previous.Kind != value.Kind {
			return fmt.Errorf("%w：触发方式在创建后固定", ErrInvalid)
		}
		endpointChanged := value.Kind == AutomationIMAP && (previous.ImapHost != value.IMAPHost ||
			previous.ImapPort != int64(value.IMAPPort) || previous.ImapUsername != value.IMAPUsername)
		if endpointChanged && password == "" {
			return fmt.Errorf("%w：修改 IMAP 服务器、端口或用户名时请重新输入密码", ErrInvalid)
		}
		credential := previous.ImapPassword
		if password != "" {
			credential, err = s.AutomationSecrets.SealText(automationIMAPScope(value.ID), password)
			if err != nil {
				return err
			}
		}
		resetPoll := value.Kind == AutomationIMAP && (endpointChanged || previous.ImapMailbox != value.IMAPMailbox)
		revisionChange := value.Kind == AutomationIMAP && (resetPoll || password != "" || previous.Enabled != flag(value.Enabled))
		saved, err = q.UpdateAgentAutomation(ctx, query.UpdateAgentAutomationParams{
			ID: value.ID, AccountID: account, Title: value.Title, Expression: value.Expression, Prompt: value.Prompt,
			NextAt: value.Next, Enabled: flag(value.Enabled), ImapHost: value.IMAPHost, ImapPort: int64(value.IMAPPort),
			ImapUsername: value.IMAPUsername, ImapMailbox: value.IMAPMailbox, ImapPassword: credential,
			RevisionChange: flag(revisionChange), ResetPoll: flag(resetPoll),
		})
		return err
	})
	if err != nil {
		return Automation{}, "", err
	}
	return automationFromRow(saved), inboxToken.value, nil
}

func (a *Automation) validate(password string) error {
	a.Title = strings.TrimSpace(a.Title)
	a.Prompt = strings.TrimSpace(a.Prompt)
	a.Expression = strings.TrimSpace(a.Expression)
	a.Next = 0
	if a.Title == "" || len(a.Title) > 320 || a.Prompt == "" || len(a.Prompt) > 16000 || len(a.Expression) > 120 {
		return ErrInvalid
	}
	if a.Kind == "" {
		a.Kind = AutomationCron
	}
	if a.Kind != AutomationIMAP && (password != "" || a.IMAPHost != "" || a.IMAPPort != 0 || a.IMAPUsername != "" || a.IMAPMailbox != "") {
		return ErrInvalid
	}
	if a.Kind != AutomationCron && a.Expression != "" {
		return ErrInvalid
	}
	switch a.Kind {
	case AutomationCron:
		schedule, err := cronParser.Parse(a.Expression)
		if err != nil {
			return fmt.Errorf("%w：请输入有效的五段 Cron 表达式", ErrInvalid)
		}
		next := schedule.Next(time.Now().UTC())
		if next.IsZero() {
			return fmt.Errorf("%w：Cron 表达式没有下一次执行时间", ErrInvalid)
		}
		a.Next = next.UnixMilli()
	case AutomationInbox:
	case AutomationIMAP:
		a.IMAPHost = strings.ToLower(strings.TrimSpace(a.IMAPHost))
		a.IMAPUsername = strings.TrimSpace(a.IMAPUsername)
		a.IMAPMailbox = strings.TrimSpace(a.IMAPMailbox)
		if a.IMAPPort == 0 {
			a.IMAPPort = 993
		}
		if a.IMAPMailbox == "" {
			a.IMAPMailbox = "INBOX"
		}
		_, ipErr := netip.ParseAddr(a.IMAPHost)
		if a.IMAPHost == "" || len(a.IMAPHost) > 253 || (ipErr != nil && strings.ContainsAny(a.IMAPHost, " \t\r\n/:@[]\\\x00")) ||
			a.IMAPPort < 1 || a.IMAPPort > 65535 || a.IMAPUsername == "" || len(a.IMAPUsername) > 320 ||
			len(a.IMAPMailbox) > 512 || len(password) > 4096 || strings.ContainsAny(a.IMAPUsername+a.IMAPMailbox+password, "\r\n\x00") {
			return fmt.Errorf("%w：IMAP 连接配置无效", ErrInvalid)
		}
	default:
		return ErrInvalid
	}
	return nil
}

func (s *Service) DeleteAutomation(ctx context.Context, account, key string) error {
	_, err := s.DB.Q.DeleteAgentAutomation(ctx, query.DeleteAgentAutomationParams{ID: key, AccountID: account})
	return err
}

func (s *Service) RunAutomationNow(ctx context.Context, account, automationID, requestID string) (string, error) {
	if !validAutomationRequestID(requestID) {
		return "", ErrInvalid
	}
	digest := sha256.Sum256([]byte(automationID + "\x00" + requestID))
	runID := fmt.Sprintf("manual_run_%x", digest)
	err := s.DB.Atomic(ctx, []db.Module{db.Accounts}, func(tx *sql.Tx) error {
		q := query.New(tx)
		rule, err := q.AgentAutomation(ctx, query.AgentAutomationParams{ID: automationID, AccountID: account})
		if err != nil {
			return err
		}
		if err := requireAutomationAccount(ctx, q, account); err != nil {
			if errors.Is(err, errAutomationAccountInactive) {
				return sql.ErrNoRows
			}
			return err
		}
		if rule.Kind != AutomationCron {
			return ErrAutomationRunRequiresCron
		}
		return q.InsertManualAgentAutomationRun(ctx, query.InsertManualAgentAutomationRunParams{
			ID: runID, AutomationID: rule.ID, AccountID: rule.AccountID, Prompt: rule.Prompt, ScheduledAt: now(),
		})
	})
	if err != nil {
		return "", err
	}
	return runID, nil
}

func (s *Service) RunAutomations(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := errors.Join(s.tickAutomations(ctx), s.tickGoals(ctx)); err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "automation poll failed", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) tickAutomations(ctx context.Context) error {
	return errors.Join(s.scheduleCronAutomations(ctx), s.deliverAutomationRuns(ctx))
}

func (s *Service) scheduleCronAutomations(ctx context.Context) error {
	var count int
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		current := time.Now().UTC()
		rows, err := q.DueAgentAutomations(ctx, current.UnixMilli())
		if err != nil {
			return err
		}
		for _, j := range rows {
			schedule, err := cronParser.Parse(j.Expression)
			if err != nil {
				return err
			}
			if err := q.InsertAgentAutomationRun(ctx, query.InsertAgentAutomationRunParams{
				ID: id.New("scheduled"), AutomationID: j.ID, AccountID: j.AccountID, Prompt: j.Prompt, ScheduledAt: j.NextAt,
			}); err != nil {
				return err
			}
			if err := q.AdvanceAgentAutomation(ctx, query.AdvanceAgentAutomationParams{NextAt: schedule.Next(current).UnixMilli(), ID: j.ID}); err != nil {
				return err
			}
		}
		count = len(rows)
		return nil
	})
	if err == nil && count > 0 {
		s.Log.DebugContext(ctx, "cron automation runs scheduled", "count", count)
	}
	return err
}

func (s *Service) deliverAutomationRuns(ctx context.Context) error {
	rows, err := s.DB.Q.UndeliveredAgentAutomationRuns(ctx, now())
	if err != nil {
		return err
	}
	var failures error
	for _, item := range rows {
		err := s.deliverAutomationRun(ctx, item.AccountID, item.ID)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(err, ErrBusy) && !errors.Is(err, ErrTokenQuota) && !errors.Is(err, ErrConfirmation) && !errors.Is(err, errAutomationAccountInactive) {
			failures = errors.Join(failures, err)
		}
		retryErr := s.DB.Q.RetryAgentAutomationRun(ctx, query.RetryAgentAutomationRunParams{
			ID: item.ID, NextAttemptAt: time.Now().Add(30 * time.Second).UnixMilli(),
		})
		failures = errors.Join(failures, retryErr)
	}
	return failures
}

func (s *Service) deliverAutomationRun(ctx context.Context, account, key string) error {
	if err := requireAutomationAccount(ctx, s.DB.For(db.Accounts).Q, account); err != nil {
		return err
	}
	clara, err := s.Clara.Ensure(ctx, account)
	if err != nil {
		return err
	}
	var runID string
	var delivered bool
	err = s.DB.Atomic(ctx, []db.Module{db.Accounts}, func(tx *sql.Tx) error {
		q := query.New(tx)
		item, err := q.UndeliveredAgentAutomationRun(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := requireAutomationAccount(ctx, q, item.AccountID); err != nil {
			return err
		}
		runID, err = s.Clara.enqueue(ctx, tx, item.AccountID, clara.ID, "automation", item.Prompt, key)
		if err != nil {
			return err
		}
		if err := q.DeliverAgentAutomationRun(ctx, key); err != nil {
			return err
		}
		delivered = true
		return nil
	})
	if err == nil {
		if delivered {
			s.Log.DebugContext(logging.WithRunID(ctx, runID), "automation run delivered", "conversation_id", clara.ID)
		}
		s.signal()
	}
	return err
}

func requireAutomationAccount(ctx context.Context, accounts *query.Queries, accountID string) error {
	owner, err := accounts.AccountByID(ctx, accountID)
	if errors.Is(err, sql.ErrNoRows) || owner.Disabled != 0 {
		return errAutomationAccountInactive
	}
	return err
}
