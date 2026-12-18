package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/automation"
	"clara/internal/db/ent/automationmessage"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/ent/residentevent"
	"clara/internal/id"
	entsql "entgo.io/ent/dialect/sql"
)

const (
	AutomationMessagePageSize = 20
	AutomationInboxMaxBytes   = 64 << 10
)

var (
	ErrAutomationInboxUnauthorized    = apperror.New("automation_inbox_unauthorized", "Invalid inbox credentials")
	ErrAutomationInboxTokenUnreadable = apperror.New("automation_inbox_token_unreadable", "Reset the inbox token to make it viewable")
	ErrAutomationPaused               = apperror.New("automation_paused", "Automation inbox is paused")
	ErrAutomationInboxConflict        = apperror.New("automation_inbox_conflict", "This idempotency key is already used for a different inbox message")
)

type AutomationMessage struct {
	ID, From, Subject, Topic, Body, BodyStatus, RawJSON string
	Cursor, ReceivedAt, ReadAt                          int64
	Delivered, ReadByClara                              bool
}

type automationInboxToken struct {
	value              string
	digest, ciphertext []byte
}

func (s *Service) newAutomationInboxToken(automationID string) (automationInboxToken, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return automationInboxToken{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	digest := sha256.Sum256([]byte(token))
	ciphertext, err := s.AutomationSecrets.SealText(automationInboxScope(automationID), token)
	if err != nil {
		return automationInboxToken{}, err
	}
	return automationInboxToken{value: token, digest: digest[:], ciphertext: ciphertext}, nil
}

func automationInboxScope(automationID string) string { return "automation.inbox:" + automationID }

func (s *Service) GetAutomationInboxToken(ctx context.Context, account, automationID string) (string, error) {
	row, err := automationInboxQuery(s.DB.Client, automationID).Where(automation.AccountIDEQ(account)).Only(ctx)
	if err != nil {
		return "", err
	}
	if len(row.InboxTokenCiphertext) == 0 {
		return "", nil
	}
	token, err := s.AutomationSecrets.OpenText(automationInboxScope(automationID), row.InboxTokenCiphertext)
	if err != nil || !automationInboxTokenMatches(token, row.InboxTokenHash) {
		return "", ErrAutomationInboxTokenUnreadable
	}
	return token, nil
}

func (s *Service) RotateAutomationInboxToken(ctx context.Context, account, automationID string) (string, error) {
	var token automationInboxToken
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		if _, err := automationInboxQuery(tx.Client(), automationID).Where(automation.AccountIDEQ(account)).OnlyID(ctx); err != nil {
			return err
		}
		var err error
		token, err = s.newAutomationInboxToken(automationID)
		if err != nil {
			return err
		}
		return tx.Automation.UpdateOneID(automationID).
			SetInboxTokenHash(token.digest).SetInboxTokenCiphertext(token.ciphertext).Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	return token.value, nil
}

func (s *Service) AuthorizeAutomationInbox(ctx context.Context, automationID, token string) error {
	_, err := authorizeAutomationInbox(ctx, s.DB.Client, automationID, token)
	return err
}

func automationInboxQuery(client *ent.Client, key string) *ent.AutomationQuery {
	return client.Automation.Query().Where(automation.IDEQ(key), automation.KindEQ(automation.KindInbox))
}

func authorizeAutomationInbox(ctx context.Context, client *ent.Client, automationID, token string) (*ent.Automation, error) {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return nil, ErrAutomationInboxUnauthorized
	}
	row, err := automationInboxQuery(client, automationID).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrAutomationInboxUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if !automationInboxTokenMatches(token, row.InboxTokenHash) {
		return nil, ErrAutomationInboxUnauthorized
	}
	err = requireAutomationAccount(ctx, client, row.AccountID)
	if errors.Is(err, errAutomationAccountInactive) {
		return nil, ErrAutomationInboxUnauthorized
	}
	return row, err
}

func automationInboxTokenMatches(token string, expected []byte) bool {
	digest := sha256.Sum256([]byte(token))
	return len(token) == base64.RawURLEncoding.EncodedLen(32) && subtle.ConstantTimeCompare(digest[:], expected) == 1
}

func (s *Service) ReceiveAutomationInbox(ctx context.Context, automationID, token, sourceKey, body string) (string, error) {
	if (sourceKey != "" && !validAutomationRequestID(sourceKey)) || len(body) > AutomationInboxMaxBytes || !utf8.ValidString(body) || !json.Valid([]byte(body)) {
		return "", ErrInvalid
	}
	if sourceKey != "" {
		sourceKey = "http:" + sourceKey
	}
	inbox, err := authorizeAutomationInbox(ctx, s.DB.Client, automationID, token)
	if err != nil {
		return "", err
	}
	var messageID string
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, inbox.AccountID); err != nil {
			if ent.IsNotFound(err) {
				return ErrAutomationInboxUnauthorized
			}
			return err
		}
		rule, err := authorizeAutomationInbox(ctx, tx.Client(), automationID, token)
		if err != nil {
			return err
		}
		messageID, err = queueAutomationInboxMessage(ctx, tx, rule, sourceKey, automationInboxMessage(body))
		return err
	})
	if err != nil {
		return "", err
	}
	return messageID, nil
}

func (s *Service) AddAutomationMessage(ctx context.Context, account, automationID, requestID, subject, topic, body string) (string, error) {
	if !validAutomationRequestID(requestID) || strings.TrimSpace(body) == "" ||
		!utf8.ValidString(subject) || !utf8.ValidString(topic) || !utf8.ValidString(body) ||
		len(subject)+len(topic)+len(body) > AutomationInboxMaxBytes {
		return "", ErrInvalid
	}
	payload, err := json.Marshal(struct {
		Subject string `json:"subject,omitempty"`
		Topic   string `json:"topic,omitempty"`
		Body    string `json:"body"`
	}{subject, topic, body})
	if err != nil {
		return "", err
	}
	if len(payload) > AutomationInboxMaxBytes {
		return "", ErrInvalid
	}
	message := AutomationMessage{Subject: subject, Topic: topic, Body: body, RawJSON: string(payload)}
	var messageID string
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		owner, err := s.DB.LockAccount(ctx, tx, account)
		if err != nil {
			return err
		}
		rule, err := ownedAutomation(ctx, tx.Client(), account, automationID)
		if err != nil {
			return err
		}
		if rule.Kind != AutomationInbox && rule.Kind != AutomationIMAP {
			return ErrInvalid
		}
		if owner.Disabled {
			return &ent.NotFoundError{}
		}
		if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		messageID, err = queueAutomationInboxMessage(ctx, tx, rule, "manual:"+requestID, message)
		return err
	})
	if err != nil {
		return "", err
	}
	return messageID, nil
}

func validAutomationRequestID(key string) bool {
	if len(key) == 0 || len(key) > 128 {
		return false
	}
	for _, ch := range key {
		if ch < '!' || ch > '~' {
			return false
		}
	}
	return true
}

func queueAutomationInboxMessage(ctx context.Context, tx *ent.Tx, rule *ent.Automation, sourceKey string, message AutomationMessage) (string, error) {
	if sourceKey != "" {
		previous, err := tx.AutomationMessage.Query().Where(automationmessage.AutomationIDEQ(rule.ID), automationmessage.SourceKeyEQ(sourceKey)).Only(ctx)
		if err == nil {
			digest := sha256.Sum256([]byte(message.RawJSON))
			if !bytes.Equal(automationPayloadDigest(previous.PayloadDigest, previous.RawJSON), digest[:]) {
				return "", ErrAutomationInboxConflict
			}
			return previous.RunID, nil
		}
		if !ent.IsNotFound(err) {
			return "", err
		}
	}
	if !rule.Enabled {
		return "", ErrAutomationPaused
	}
	message.ID = id.New("automation_message")
	if sourceKey == "" {
		sourceKey = "generated:" + message.ID
	}
	err := insertAutomationMessage(ctx, tx, rule, sourceKey, message)
	return message.ID, err
}

func automationInboxMessage(body string) AutomationMessage {
	var payload map[string]json.RawMessage
	_ = json.Unmarshal([]byte(body), &payload)
	message := AutomationMessage{RawJSON: body}
	_ = json.Unmarshal(payload["from"], &message.From)
	_ = json.Unmarshal(payload["subject"], &message.Subject)
	_ = json.Unmarshal(payload["topic"], &message.Topic)
	_ = json.Unmarshal(payload["body"], &message.Body)
	return message
}

func insertAutomationMessage(ctx context.Context, tx *ent.Tx, rule *ent.Automation, sourceKey string, message AutomationMessage) error {
	if err := tx.AutomationRun.Create().SetID(message.ID).SetAutomationID(rule.ID).SetAccountID(rule.AccountID).
		SetPrompt(rule.Prompt).SetScheduledAt(now()).Exec(ctx); err != nil {
		return err
	}
	return tx.AutomationMessage.Create().SetRunID(message.ID).SetAutomationID(rule.ID).SetSourceKey(sourceKey).
		SetSender(message.From).SetSubject(message.Subject).SetTopic(message.Topic).SetBody(message.Body).
		SetBodyStatus(message.BodyStatus).SetRawJSON(message.RawJSON).SetReadByClara(false).
		SetPayloadDigest(automationPayloadDigest(nil, message.RawJSON)).Exec(ctx)
}

func automationPayloadDigest(saved []byte, payload string) []byte {
	if len(saved) == sha256.Size {
		return saved
	}
	digest := sha256.Sum256([]byte(payload))
	return digest[:]
}

func (s *Service) ListAutomationMessages(ctx context.Context, account, automationID string, before int64) ([]AutomationMessage, error) {
	if before < 0 {
		return nil, ErrInvalid
	}
	var messages []AutomationMessage
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		if _, err := ownedAutomation(ctx, tx.Client(), account, automationID); err != nil {
			return err
		}
		selected := tx.AutomationMessage.Query().Where(automationmessage.AutomationIDEQ(automationID), automationmessage.DeletedAtEQ(0))
		if before > 0 {
			selected.Where(automationmessage.IDLT(before))
		}
		rows, err := selected.Order(automationmessage.ByID(entsql.OrderDesc())).Limit(AutomationMessagePageSize + 1).
			WithRun().All(ctx)
		if err != nil {
			return err
		}
		if err := loadLegacyInboxReceipts(ctx, tx, account, rows); err != nil {
			return err
		}
		messages = make([]AutomationMessage, 0, len(rows))
		for _, row := range rows {
			run := row.Edges.Run
			raw := row.RawJSON
			if inboxSource(row.SourceKey) == "imap" {
				raw = ""
			}
			messages = append(messages, AutomationMessage{
				ID: row.RunID, From: row.Sender, Subject: row.Subject, Topic: row.Topic, Body: row.Body, BodyStatus: row.BodyStatus,
				RawJSON: raw, Cursor: row.ID, ReceivedAt: run.ScheduledAt, ReadAt: row.ReadAt,
				Delivered: run.Delivered, ReadByClara: row.ReadByClara != nil && *row.ReadByClara,
			})
		}
		return nil
	})
	return messages, err
}

// Older messages carried their content in the event and have no tool receipt.
func loadLegacyInboxReceipts(ctx context.Context, tx *ent.Tx, account string, rows []*ent.AutomationMessage) error {
	var legacy []*ent.AutomationMessage
	for _, row := range rows {
		if row.ReadByClara == nil {
			legacy = append(legacy, row)
		}
	}
	if len(legacy) == 0 {
		return nil
	}
	resident, err := tx.ResidentAgent.Query().Where(residentagent.AccountIDEQ(account)).Only(ctx)
	if err != nil {
		return ent.MaskNotFound(err)
	}
	keys := make([]string, 0, 2*len(legacy))
	byKey := make(map[string]*ent.AutomationMessage, 2*len(legacy))
	for _, row := range legacy {
		key := resident.ConversationID + ":automation:" + row.RunID
		current := id.Derive("event", "resident", key)
		keys = append(keys, key, current)
		byKey[key], byKey[current] = row, row
	}
	events, err := tx.ResidentEvent.Query().Where(residentevent.AgentIDEQ(resident.ID), residentevent.KindEQ("automation"),
		residentevent.DeliveredEQ(true), residentevent.KeyIn(keys...)).Select(residentevent.FieldKey).Strings(ctx)
	if err != nil {
		return err
	}
	for _, key := range events {
		byKey[key].ReadByClara = new(true)
	}
	return nil
}

func (s *Service) CheckAutomationMessageAccess(ctx context.Context, account, automationID, messageID string) error {
	_, err := s.DB.AutomationMessage.Query().Where(automationmessage.RunIDEQ(messageID),
		automationmessage.AutomationIDEQ(automationID), automationmessage.DeletedAtEQ(0),
		automationmessage.HasAutomationWith(automation.AccountIDEQ(account))).OnlyID(ctx)
	return err
}

func (s *Service) DeleteAutomationMessage(ctx context.Context, account, automationID, messageID string) (bool, error) {
	var canceled bool
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		value, err := tx.AutomationMessage.Query().Where(automationmessage.RunIDEQ(messageID),
			automationmessage.AutomationIDEQ(automationID), automationmessage.HasAutomationWith(automation.AccountIDEQ(account))).
			WithRun().Only(ctx)
		if err != nil {
			return err
		}
		canceled = !value.Edges.Run.Delivered
		if value.DeletedAt != 0 {
			return nil
		}
		if err := tx.AutomationMessage.UpdateOneID(value.ID).SetDeletedAt(now()).
			SetPayloadDigest(automationPayloadDigest(value.PayloadDigest, value.RawJSON)).
			SetSender("").SetSubject("").SetTopic("").SetBody("").SetBodyStatus("").SetRawJSON("").Exec(ctx); err != nil {
			return err
		}
		return tx.AutomationRun.UpdateOneID(messageID).SetPrompt("").Exec(ctx)
	})
	return canceled && err == nil, err
}
