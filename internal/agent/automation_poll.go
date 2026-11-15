package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/util/id"
)

type AutomationIMAPPoll struct {
	AutomationID, AccountID, IMAPHost, IMAPUsername, IMAPMailbox string
	TriggerRevision, IMAPPort, IMAPUIDValidity, IMAPLastUID      int64
	IMAPNextCheckAt                                              int64
	IMAPPassword                                                 []byte
}

type AutomationIMAPMessage struct {
	UID        int64  `json:"uid"`
	From       string `json:"from,omitempty"`
	Subject    string `json:"subject,omitempty"`
	Body       string `json:"body,omitempty"`
	BodyStatus string `json:"body_status,omitempty"`
}

func automationIMAPScope(automationID string) string { return "automation.imap:" + automationID }

func (s *Service) DueAutomationIMAPPolls(ctx context.Context, nowAt int64) ([]AutomationIMAPPoll, error) {
	rows, err := s.DB.Q.DueAutomationIMAPPolls(ctx, nowAt)
	if err != nil {
		return nil, err
	}
	polls := make([]AutomationIMAPPoll, 0, len(rows))
	activeAccounts := make(map[string]bool)
	for _, row := range rows {
		active, checked := activeAccounts[row.AccountID]
		if !checked {
			err := requireAutomationAccount(ctx, s.DB.For(db.Accounts).Q, row.AccountID)
			if err != nil && !errors.Is(err, errAutomationAccountInactive) {
				return nil, err
			}
			active = err == nil
			activeAccounts[row.AccountID] = active
		}
		if !active {
			continue
		}
		polls = append(polls, AutomationIMAPPoll{
			AutomationID: row.ID, AccountID: row.AccountID, TriggerRevision: row.TriggerRevision,
			IMAPHost: row.ImapHost, IMAPPort: row.ImapPort, IMAPUsername: row.ImapUsername,
			IMAPMailbox: row.ImapMailbox, IMAPPassword: row.ImapPassword,
			IMAPUIDValidity: row.ImapUidValidity, IMAPLastUID: row.ImapLastUid, IMAPNextCheckAt: row.ImapNextCheckAt,
		})
	}
	return polls, nil
}

func (s *Service) CommitAutomationIMAPPoll(ctx context.Context, poll AutomationIMAPPoll, uidValidity, lastUID, nextPollAt int64, messages []AutomationIMAPMessage, status string) error {
	return s.DB.Atomic(ctx, []db.Module{db.Accounts}, func(tx *sql.Tx) error {
		q := query.New(tx)
		rule, err := q.AgentAutomation(ctx, query.AgentAutomationParams{ID: poll.AutomationID, AccountID: poll.AccountID})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if rule.Enabled == 0 || rule.Kind != AutomationIMAP || rule.TriggerRevision != poll.TriggerRevision ||
			rule.ImapNextCheckAt != poll.IMAPNextCheckAt || rule.ImapUidValidity != poll.IMAPUIDValidity || rule.ImapLastUid != poll.IMAPLastUID {
			return nil
		}
		if err := requireAutomationAccount(ctx, q, rule.AccountID); err != nil {
			if errors.Is(err, errAutomationAccountInactive) {
				return nil
			}
			return err
		}
		if status != "" {
			uidValidity, lastUID = rule.ImapUidValidity, rule.ImapLastUid
			messages = nil
		}
		mailbox := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s\x00%s", rule.ImapHost, rule.ImapPort, rule.ImapUsername, rule.ImapMailbox))
		for _, mail := range messages {
			key := fmt.Sprintf("imap:%x:%d:%d", mailbox, uidValidity, mail.UID)
			_, err := q.AutomationMessageBySource(ctx, query.AutomationMessageBySourceParams{AutomationID: rule.ID, SourceKey: key})
			if err == nil {
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			body, err := json.Marshal(mail)
			if err != nil {
				return err
			}
			message := AutomationMessage{
				ID: id.New("automation_message"), From: mail.From, Subject: mail.Subject, Body: mail.Body, BodyStatus: mail.BodyStatus,
			}
			if err := insertAutomationMessage(ctx, q, rule, key, "an IMAP email", string(body), message); err != nil {
				return err
			}
		}
		return q.UpdateAutomationIMAPPoll(ctx, query.UpdateAutomationIMAPPollParams{
			ID: rule.ID, ImapUidValidity: uidValidity, ImapLastUid: lastUID,
			ImapNextCheckAt: nextPollAt, ImapLastCheckedAt: now(), ImapError: status,
		})
	})
}
