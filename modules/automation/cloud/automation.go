package automation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/automation"
	"clara/ent/cloud/automationmessage"
	"clara/ent/cloud/automationrun"
	"clara/internal/apperror"
	"clara/internal/logging"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
	"clara/pkg/util/id"
	"github.com/robfig/cron/v3"
)

const (
	AutomationCron  = "cron"
	AutomationInbox = "inbox"
	AutomationIMAP  = "imap"
)

type Automation struct {
	ID                string `json:"id"`
	Kind              string `json:"kind"`
	Title             string `json:"title"`
	Expression        string `json:"expression,omitempty"`
	Prompt            string `json:"prompt"`
	Next              int64  `json:"next_at,omitempty"`
	Enabled           bool   `json:"enabled"`
	IMAPHost          string `json:"imap_host,omitempty"`
	IMAPUsername      string `json:"imap_username,omitempty"`
	IMAPMailbox       string `json:"imap_mailbox,omitempty"`
	IMAPPort          int    `json:"imap_port,omitempty"`
	IMAPHasPassword   bool   `json:"imap_has_password,omitempty"`
	IMAPLastCheckedAt int64  `json:"imap_last_checked_at,omitempty"`
	IMAPError         string `json:"imap_error,omitempty"`
}

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

var (
	ErrAutomationAccountInactive = errors.New("automation account inactive")
	ErrAutomationRunRequiresCron = apperror.New("automation_run_requires_cron", "Only scheduled automations can run immediately")
)

func AutomationFromRow(row *ent.Automation) Automation {
	return Automation{
		ID: row.ID, Kind: string(row.Kind), Title: row.Title, Expression: row.Expression,
		Prompt: row.Prompt, Next: row.NextAt, Enabled: row.Enabled,
		IMAPHost: row.ImapHost, IMAPPort: int(row.ImapPort), IMAPUsername: row.ImapUsername,
		IMAPMailbox: row.ImapMailbox, IMAPHasPassword: len(row.ImapPassword) != 0,
		IMAPLastCheckedAt: row.ImapLastCheckedAt, IMAPError: row.ImapError,
	}
}

func (s *Service) List(ctx context.Context, owner string) ([]Automation, error) {
	rows, err := s.DB.Automation.Query().Where(automation.AccountIDEQ(owner)).Order(ent.Asc(automation.FieldTitle, automation.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Automation, 0, len(rows))
	for _, row := range rows {
		out = append(out, AutomationFromRow(row))
	}
	return out, nil
}

func (s *Service) Put(ctx context.Context, account string, value Automation) (Automation, error) {
	saved, _, err := s.PutWithCredentials(ctx, account, value, "")
	return saved, err
}

func (s *Service) PutWithCredentials(ctx context.Context, account string, value Automation, password string) (Automation, string, error) {
	if err := value.validate(password); err != nil {
		return Automation{}, "", err
	}
	var saved *ent.Automation
	inboxToken := automationInboxToken{digest: []byte{}, ciphertext: []byte{}}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		if value.ID == "" {
			value.ID = id.New("automation")
			var err error
			credential := []byte{}
			switch value.Kind {
			case AutomationInbox:
				inboxToken, err = s.newAutomationInboxToken(value.ID)
			case AutomationIMAP:
				if password == "" {
					return apperror.Wrap(host.ErrInvalid, "imap_password_required", "Enter the IMAP password", nil)
				}
				credential, err = s.AutomationSecrets.SealText(automationIMAPScope(value.ID), password)
			}
			if err != nil {
				return err
			}
			saved, err = tx.Automation.Create().SetID(value.ID).SetAccountID(account).SetKind(automation.Kind(value.Kind)).
				SetTitle(value.Title).SetExpression(value.Expression).SetPrompt(value.Prompt).SetNextAt(value.Next).
				SetEnabled(value.Enabled).SetInboxTokenHash(inboxToken.digest).SetInboxTokenCiphertext(inboxToken.ciphertext).
				SetImapHost(value.IMAPHost).SetImapPort(int64(value.IMAPPort)).SetImapUsername(value.IMAPUsername).
				SetImapMailbox(value.IMAPMailbox).SetImapPassword(credential).Save(ctx)
			return err
		}
		previous, err := OwnedAutomation(ctx, tx.Client(), account, value.ID)
		if err != nil {
			return err
		}
		if string(previous.Kind) != value.Kind {
			return apperror.Wrap(host.ErrInvalid, "automation_trigger_immutable", "Trigger type cannot change after creation", nil)
		}
		endpointChanged := value.Kind == AutomationIMAP && (previous.ImapHost != value.IMAPHost ||
			previous.ImapPort != int64(value.IMAPPort) || previous.ImapUsername != value.IMAPUsername)
		if endpointChanged && password == "" {
			return apperror.Wrap(host.ErrInvalid, "imap_password_required_for_change", "Enter the password again when changing the IMAP server, port, or username", nil)
		}
		resetPoll := value.Kind == AutomationIMAP && (endpointChanged || previous.ImapMailbox != value.IMAPMailbox)
		revisionChange := value.Kind == AutomationIMAP && (resetPoll || password != "" || previous.Enabled != value.Enabled)
		change := tx.Automation.UpdateOneID(value.ID).SetTitle(value.Title).SetExpression(value.Expression).
			SetPrompt(value.Prompt).SetNextAt(value.Next).SetEnabled(value.Enabled).SetImapHost(value.IMAPHost).
			SetImapPort(int64(value.IMAPPort)).SetImapUsername(value.IMAPUsername).SetImapMailbox(value.IMAPMailbox)
		if password != "" {
			credential, err := s.AutomationSecrets.SealText(automationIMAPScope(value.ID), password)
			if err != nil {
				return err
			}
			change.SetImapPassword(credential)
		}
		if revisionChange {
			change.AddTriggerRevision(1).SetImapNextCheckAt(0)
		}
		if resetPoll {
			change.SetImapUIDValidity(0).SetImapLastUID(0).SetImapLastCheckedAt(0).SetImapError("")
		}
		saved, err = change.Save(ctx)
		return err
	})
	if err != nil {
		return Automation{}, "", err
	}
	return AutomationFromRow(saved), inboxToken.value, nil
}

func (a *Automation) validate(password string) error {
	a.Title = strings.TrimSpace(a.Title)
	a.Prompt = strings.TrimSpace(a.Prompt)
	a.Expression = strings.TrimSpace(a.Expression)
	a.Next = 0
	if a.Title == "" || len(a.Title) > 320 || a.Prompt == "" || len(a.Prompt) > 16000 || len(a.Expression) > 120 {
		return host.ErrInvalid
	}
	a.Kind = cmp.Or(a.Kind, AutomationCron)
	if a.Kind != AutomationIMAP && (password != "" || a.IMAPHost != "" || a.IMAPPort != 0 || a.IMAPUsername != "" || a.IMAPMailbox != "") {
		return host.ErrInvalid
	}
	if a.Kind != AutomationCron && a.Expression != "" {
		return host.ErrInvalid
	}
	switch a.Kind {
	case AutomationCron:
		schedule, err := cronParser.Parse(a.Expression)
		if err != nil {
			return apperror.Wrap(host.ErrInvalid, "automation_cron_invalid", "Enter a valid five-field cron expression", nil)
		}
		next := schedule.Next(time.Now().UTC())
		if next.IsZero() {
			return apperror.Wrap(host.ErrInvalid, "automation_cron_no_next_run", "The cron expression has no next run", nil)
		}
		a.Next = next.UnixMilli()
	case AutomationInbox:
	case AutomationIMAP:
		a.IMAPHost = strings.ToLower(strings.TrimSpace(a.IMAPHost))
		a.IMAPUsername = strings.TrimSpace(a.IMAPUsername)
		a.IMAPMailbox = strings.TrimSpace(a.IMAPMailbox)
		a.IMAPPort = cmp.Or(a.IMAPPort, 993)
		a.IMAPMailbox = cmp.Or(a.IMAPMailbox, "INBOX")
		_, ipErr := netip.ParseAddr(a.IMAPHost)
		if a.IMAPHost == "" || len(a.IMAPHost) > 253 || (ipErr != nil && strings.ContainsAny(a.IMAPHost, " \t\r\n/:@[]\\\x00")) ||
			a.IMAPPort < 1 || a.IMAPPort > 65535 || a.IMAPUsername == "" || len(a.IMAPUsername) > 320 ||
			len(a.IMAPMailbox) > 512 || len(password) > 4096 || strings.ContainsAny(a.IMAPUsername+a.IMAPMailbox+password, "\r\n\x00") {
			return apperror.Wrap(host.ErrInvalid, "imap_configuration_invalid", "Invalid IMAP connection settings", nil)
		}
	default:
		return host.ErrInvalid
	}
	return nil
}

func OwnedAutomation(ctx context.Context, client *ent.Client, owner, key string) (*ent.Automation, error) {
	return client.Automation.Query().Where(automation.AccountIDEQ(owner), automation.IDEQ(key)).Only(ctx)
}

func (s *Service) Delete(ctx context.Context, account, key string) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return ent.MaskNotFound(err)
		}
		_, err := tx.Automation.Delete().Where(automation.IDEQ(key), automation.AccountIDEQ(account)).Exec(ctx)
		return err
	})
}

func (s *Service) RunNow(ctx context.Context, account, automationID, requestID string) (string, error) {
	if !validAutomationRequestID(requestID) {
		return "", host.ErrInvalid
	}
	runID := id.Derive("manual_run", "automation.manual_run", automationID+"\x00"+requestID)
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		owner, err := s.DB.LockAccount(ctx, tx, account)
		if err != nil {
			return err
		}
		rule, err := OwnedAutomation(ctx, tx.Client(), account, automationID)
		if err != nil {
			return err
		}
		if owner.Disabled {
			return &ent.NotFoundError{}
		}
		if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		if rule.Kind != automation.KindCron {
			return ErrAutomationRunRequiresCron
		}
		return tx.AutomationRun.Create().SetID(runID).SetAutomationID(rule.ID).SetAccountID(rule.AccountID).
			SetPrompt(rule.Prompt).SetScheduledAt(host.Now()).OnConflictColumns(automationrun.FieldID).Ignore().Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	return runID, nil
}

func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.TickAutomations(ctx); err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "automation poll failed", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) TickAutomations(ctx context.Context) error {
	return errors.Join(s.scheduleCronAutomations(ctx), s.DeliverAutomationRuns(ctx))
}

func (s *Service) scheduleCronAutomations(ctx context.Context) error {
	current := time.Now().UTC()
	allowed, err := billing.PersonalAgentAccounts(store.WithoutDebugLogging(ctx), s.DB.Client, current.UnixMilli())
	if err != nil {
		return err
	}
	rows, err := s.DB.Automation.Query().Where(automation.KindEQ(automation.KindCron), automation.EnabledEQ(true),
		automation.HasAccountWith(allowed),
		automation.NextAtGT(0), automation.NextAtLTE(current.UnixMilli())).
		Order(ent.Asc(automation.FieldNextAt, automation.FieldID)).Limit(64).All(store.WithoutDebugLogging(ctx))
	if err != nil {
		return err
	}
	var count int
	var failures error
	for _, row := range rows {
		scheduled := false
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, row.AccountID); err != nil {
				return ent.MaskNotFound(err)
			}
			rule, err := OwnedAutomation(ctx, tx.Client(), row.AccountID, row.ID)
			if err != nil {
				return ent.MaskNotFound(err)
			}
			if !rule.Enabled || rule.Kind != automation.KindCron || rule.NextAt <= 0 || rule.NextAt > current.UnixMilli() {
				return nil
			}
			rights, err := billing.ResolveRights(ctx, tx.Client(), row.AccountID, host.Now())
			if err != nil || !rights.PersonalAgent {
				return err
			}
			schedule, err := cronParser.Parse(rule.Expression)
			if err != nil {
				return err
			}
			if err := tx.AutomationRun.Create().SetID(id.New("scheduled")).SetAutomationID(rule.ID).
				SetAccountID(rule.AccountID).SetPrompt(rule.Prompt).SetScheduledAt(rule.NextAt).Exec(ctx); err != nil {
				return err
			}
			if err := tx.Automation.UpdateOneID(rule.ID).SetNextAt(schedule.Next(current).UnixMilli()).Exec(ctx); err != nil {
				return err
			}
			scheduled = true
			return nil
		})
		if err != nil {
			failures = errors.Join(failures, err)
		} else if scheduled {
			count++
		}
	}
	if count > 0 {
		s.Log.DebugContext(ctx, "cron automation runs scheduled", "count", count)
	}
	return failures
}

func pendingAutomationRuns(client *ent.Client) *ent.AutomationRunQuery {
	return client.AutomationRun.Query().Where(automationrun.DeliveredEQ(false),
		automationrun.Not(automationrun.HasAutomationMessagesWith(automationmessage.DeletedAtGT(0))))
}

func (s *Service) ReadyAutomationRuns(ctx context.Context, at int64) ([]*ent.AutomationRun, error) {
	allowed, err := billing.PersonalAgentAccounts(ctx, s.DB.Client, at)
	if err != nil {
		return nil, err
	}
	return pendingAutomationRuns(s.DB.Client).Where(automationrun.NextAttemptAtLTE(at), automationrun.HasAccountWith(allowed)).
		Order(ent.Asc(automationrun.FieldScheduledAt, automationrun.FieldID)).Limit(64).All(ctx)
}

type RetryDelay func(*ent.AutomationRun, error) time.Duration

func defaultRetryDelay(*ent.AutomationRun, error) time.Duration { return 30 * time.Second }

func (s *Service) DeliverAutomationRuns(ctx context.Context) error {
	rows, err := s.ReadyAutomationRuns(store.WithoutDebugLogging(ctx), host.Now())
	if err != nil {
		return err
	}
	var failures error
	for _, item := range rows {
		err := s.DeliverAutomationRun(ctx, item.AccountID, item.ID)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(err, host.ErrBusy) && !errors.Is(err, host.ErrPersonalAgent) && !errors.Is(err, host.ErrConfirmation) && !errors.Is(err, ErrAutomationAccountInactive) {
			failures = errors.Join(failures, err)
		}
		retryErr := s.DB.AutomationRun.Update().Where(automationrun.IDEQ(item.ID), automationrun.DeliveredEQ(false)).
			SetNextAttemptAt(time.Now().Add(retryDelay(item, err)).UnixMilli()).Exec(ctx)
		failures = errors.Join(failures, retryErr)
	}
	return failures
}

func (s *Service) DeliverAutomationRun(ctx context.Context, account, key string) error {
	if err := RequireAutomationAccount(ctx, s.DB.Client, account); err != nil {
		return err
	}
	clara, err := s.Conversations.Ensure(ctx, account)
	if err != nil {
		return err
	}
	var runID string
	var delivered bool
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		owner, err := s.DB.LockAccount(ctx, tx, account)
		if ent.IsNotFound(err) {
			return ErrAutomationAccountInactive
		}
		if err != nil {
			return err
		}
		item, err := pendingAutomationRuns(tx.Client()).Where(automationrun.IDEQ(key), automationrun.AccountIDEQ(account)).
			WithAutomationMessages(func(q *ent.AutomationMessageQuery) {
				q.Select(automationmessage.FieldRunID)
			}).Only(ctx)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		if owner.Disabled {
			return ErrAutomationAccountInactive
		}
		kind, body := "automation", item.Prompt
		if message := item.Edges.AutomationMessages; message != nil {
			kind, body = AutomationInbox, message.RunID
		}
		runID, err = s.Conversations.EnqueueResident(ctx, tx, account, clara.ID, kind, body, key)
		if err != nil {
			return err
		}
		if err := tx.AutomationRun.UpdateOneID(key).SetDelivered(true).Exec(ctx); err != nil {
			return err
		}
		s.DB.NotifyAccountActivityAfterCommit(tx, account)
		delivered = true
		return nil
	})
	if err == nil {
		if delivered {
			s.Log.DebugContext(logging.WithRunID(ctx, runID), "automation run delivered", "conversation_id", clara.ID)
		}
		s.Signal()
	}
	return err
}

func RequireAutomationAccount(ctx context.Context, client *ent.Client, accountID string) error {
	_, err := client.Account.Query().Where(account.IDEQ(accountID), account.DisabledEQ(false)).OnlyID(ctx)
	if ent.IsNotFound(err) {
		return ErrAutomationAccountInactive
	}
	if err != nil {
		return err
	}
	return host.RequirePersonalAgent(ctx, client, accountID)
}
