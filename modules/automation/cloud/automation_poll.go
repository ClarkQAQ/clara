package automation

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/automation"
	"clara/ent/cloud/automationmessage"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/util/id"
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
	allowed, err := billing.PersonalAgentAccounts(ctx, s.DB.Client, nowAt)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Automation.Query().Where(automation.KindEQ(automation.KindImap), automation.EnabledEQ(true),
		automation.ImapNextCheckAtLTE(nowAt), automation.HasAccountWith(account.DisabledEQ(false), allowed)).
		Order(ent.Asc(automation.FieldImapNextCheckAt, automation.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	polls := make([]AutomationIMAPPoll, 0, len(rows))
	for _, row := range rows {
		polls = append(polls, AutomationIMAPPoll{
			AutomationID: row.ID, AccountID: row.AccountID, TriggerRevision: row.TriggerRevision,
			IMAPHost: row.ImapHost, IMAPPort: row.ImapPort, IMAPUsername: row.ImapUsername,
			IMAPMailbox: row.ImapMailbox, IMAPPassword: row.ImapPassword,
			IMAPUIDValidity: row.ImapUIDValidity, IMAPLastUID: row.ImapLastUID, IMAPNextCheckAt: row.ImapNextCheckAt,
		})
	}
	return polls, nil
}

func (s *Service) CommitAutomationIMAPPoll(ctx context.Context, poll AutomationIMAPPoll, uidValidity, lastUID, nextPollAt int64, messages []AutomationIMAPMessage, status string) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		owner, err := s.DB.LockAccount(ctx, tx, poll.AccountID)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil || owner.Disabled {
			return err
		}
		rights, err := billing.ResolveRights(ctx, tx.Client(), poll.AccountID, host.Now())
		if err != nil || !rights.PersonalAgent {
			return err
		}
		rule, err := OwnedAutomation(ctx, tx.Client(), poll.AccountID, poll.AutomationID)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !rule.Enabled || rule.Kind != automation.KindImap || rule.TriggerRevision != poll.TriggerRevision ||
			rule.ImapNextCheckAt != poll.IMAPNextCheckAt || rule.ImapUIDValidity != poll.IMAPUIDValidity || rule.ImapLastUID != poll.IMAPLastUID {
			return nil
		}
		if status != "" {
			uidValidity, lastUID = rule.ImapUIDValidity, rule.ImapLastUID
			messages = nil
		}
		mailbox := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s\x00%s", rule.ImapHost, rule.ImapPort, rule.ImapUsername, rule.ImapMailbox))
		for _, mail := range messages {
			key := fmt.Sprintf("imap:%x:%d:%d", mailbox, uidValidity, mail.UID)
			saved, err := tx.AutomationMessage.Query().Where(automationmessage.AutomationIDEQ(rule.ID),
				automationmessage.SourceKeyEQ(key)).Exist(ctx)
			if err != nil {
				return err
			}
			if saved {
				continue
			}
			body, err := json.Marshal(mail)
			if err != nil {
				return err
			}
			message := AutomationMessage{
				ID: id.New("automation_message"), From: mail.From, Subject: mail.Subject, Body: mail.Body, BodyStatus: mail.BodyStatus,
				RawJSON: string(body),
			}
			if err := insertAutomationMessage(ctx, tx, rule, key, message); err != nil {
				return err
			}
		}
		return tx.Automation.UpdateOneID(rule.ID).SetImapUIDValidity(uidValidity).SetImapLastUID(lastUID).
			SetImapNextCheckAt(nextPollAt).SetImapLastCheckedAt(host.Now()).SetImapError(status).Exec(ctx)
	})
}
