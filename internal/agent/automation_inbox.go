package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/util/id"
)

const (
	AutomationMessagePageSize = 20
	AutomationInboxMaxBytes   = 64 << 10
)

var (
	ErrAutomationInboxUnauthorized    = errors.New("收件箱凭证无效")
	ErrAutomationInboxTokenUnreadable = errors.New("收件令牌无法读取，重置后可查看")
	ErrAutomationPaused               = errors.New("收件箱已暂停")
	ErrAutomationInboxConflict        = errors.New("该幂等键已用于不同的收件内容")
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
	row, err := s.DB.Q.AutomationInboxCredential(ctx, query.AutomationInboxCredentialParams{ID: automationID, AccountID: account})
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
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if _, err := q.AutomationInboxCredential(ctx, query.AutomationInboxCredentialParams{ID: automationID, AccountID: account}); err != nil {
			return err
		}
		var err error
		token, err = s.newAutomationInboxToken(automationID)
		if err != nil {
			return err
		}
		return q.UpdateAutomationInboxToken(ctx, query.UpdateAutomationInboxTokenParams{
			ID: automationID, AccountID: account, InboxTokenHash: token.digest, InboxTokenCiphertext: token.ciphertext,
		})
	})
	if err != nil {
		return "", err
	}
	return token.value, nil
}

func (s *Service) AuthorizeAutomationInbox(ctx context.Context, automationID, token string) error {
	_, err := authorizeAutomationInbox(ctx, s.DB.Q, s.DB.For(db.Accounts).Q, automationID, token)
	return err
}

func authorizeAutomationInbox(ctx context.Context, q, accounts *query.Queries, automationID, token string) (query.AutomationInboxRow, error) {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return query.AutomationInboxRow{}, ErrAutomationInboxUnauthorized
	}
	row, err := q.AutomationInbox(ctx, automationID)
	if errors.Is(err, sql.ErrNoRows) {
		return row, ErrAutomationInboxUnauthorized
	}
	if err != nil {
		return row, err
	}
	if !automationInboxTokenMatches(token, row.InboxTokenHash) {
		return row, ErrAutomationInboxUnauthorized
	}
	err = requireAutomationAccount(ctx, accounts, row.AccountID)
	if errors.Is(err, errAutomationAccountInactive) {
		return row, ErrAutomationInboxUnauthorized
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
	var messageID string
	err := s.DB.Atomic(ctx, []db.Module{db.Accounts}, func(tx *sql.Tx) error {
		q := query.New(tx)
		inbox, err := authorizeAutomationInbox(ctx, q, q, automationID, token)
		if err != nil {
			return err
		}
		rule := query.Automation{ID: inbox.ID, AccountID: inbox.AccountID, Prompt: inbox.Prompt, Enabled: inbox.Enabled}
		messageID, err = queueAutomationInboxMessage(ctx, q, rule, sourceKey, "the HTTP inbox", automationInboxMessage(body))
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
	err = s.DB.Atomic(ctx, []db.Module{db.Accounts}, func(tx *sql.Tx) error {
		q := query.New(tx)
		rule, err := q.AgentAutomation(ctx, query.AgentAutomationParams{ID: automationID, AccountID: account})
		if err != nil {
			return err
		}
		if rule.Kind != AutomationInbox && rule.Kind != AutomationIMAP {
			return ErrInvalid
		}
		if err := requireAutomationAccount(ctx, q, account); err != nil {
			if errors.Is(err, errAutomationAccountInactive) {
				return sql.ErrNoRows
			}
			return err
		}
		messageID, err = queueAutomationInboxMessage(ctx, q, rule, "manual:"+requestID, "a manually added inbox message", message)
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

func queueAutomationInboxMessage(ctx context.Context, q *query.Queries, rule query.Automation, sourceKey, source string, message AutomationMessage) (string, error) {
	if sourceKey != "" {
		previous, err := q.AutomationMessageBySource(ctx, query.AutomationMessageBySourceParams{AutomationID: rule.ID, SourceKey: sourceKey})
		if err == nil {
			digest := sha256.Sum256([]byte(message.RawJSON))
			if !bytes.Equal(automationPayloadDigest(previous.PayloadDigest, previous.RawJson), digest[:]) {
				return "", ErrAutomationInboxConflict
			}
			return previous.ID, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	if rule.Enabled == 0 {
		return "", ErrAutomationPaused
	}
	message.ID = id.New("automation_message")
	if sourceKey == "" {
		sourceKey = "generated:" + message.ID
	}
	err := insertAutomationMessage(ctx, q, rule, sourceKey, source, message.RawJSON, message)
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

func insertAutomationMessage(ctx context.Context, q *query.Queries, rule query.Automation, sourceKey, source, payload string, message AutomationMessage) error {
	instruction, err := prompts.Render("automation-input", struct {
		Task, Source string
	}{Task: rule.Prompt, Source: source})
	if err != nil {
		return err
	}
	if err := q.InsertAgentAutomationRun(ctx, query.InsertAgentAutomationRunParams{
		ID: message.ID, AutomationID: rule.ID, AccountID: rule.AccountID,
		Prompt: instruction + "\n" + payload, ScheduledAt: now(),
	}); err != nil {
		return err
	}
	return q.InsertAutomationMessage(ctx, query.InsertAutomationMessageParams{
		ID: message.ID, AutomationID: rule.ID, SourceKey: sourceKey, Sender: message.From,
		Subject: message.Subject, Topic: message.Topic, Body: message.Body, BodyStatus: message.BodyStatus,
		RawJson: message.RawJSON, PayloadDigest: automationPayloadDigest(nil, payload),
	})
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
	if _, err := s.DB.Q.AgentAutomation(ctx, query.AgentAutomationParams{ID: automationID, AccountID: account}); err != nil {
		return nil, err
	}
	rows, err := s.DB.Q.ListAutomationMessages(ctx, query.ListAutomationMessagesParams{
		AccountID: account, AutomationID: automationID, Before: before, PageLimit: AutomationMessagePageSize + 1,
	})
	if err != nil {
		return nil, err
	}
	messages := make([]AutomationMessage, 0, len(rows))
	for _, row := range rows {
		messages = append(messages, AutomationMessage{
			ID: row.ID, From: row.Sender, Subject: row.Subject, Topic: row.Topic, Body: row.Body, BodyStatus: row.BodyStatus,
			RawJSON: row.RawJson, Cursor: row.Sequence, ReceivedAt: row.ScheduledAt, ReadAt: row.ReadAt, Delivered: row.Delivered != 0,
			ReadByClara: row.ReadByClara != 0,
		})
	}
	return messages, nil
}

func (s *Service) CheckAutomationMessageAccess(ctx context.Context, account, automationID, messageID string) error {
	_, err := s.DB.Q.VisibleAutomationMessage(ctx, query.VisibleAutomationMessageParams{
		ID: messageID, AutomationID: automationID, AccountID: account,
	})
	return err
}

func (s *Service) DeleteAutomationMessage(ctx context.Context, account, automationID, messageID string) (bool, error) {
	var canceled bool
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		value, err := q.AutomationMessageForDeletion(ctx, query.AutomationMessageForDeletionParams{
			ID: messageID, AutomationID: automationID, AccountID: account,
		})
		if err != nil {
			return err
		}
		canceled = value.Delivered == 0
		if value.DeletedAt != 0 {
			return nil
		}
		if err := q.DeleteAutomationMessageContent(ctx, query.DeleteAutomationMessageContentParams{
			ID: messageID, DeletedAt: now(), PayloadDigest: automationPayloadDigest(value.PayloadDigest, value.RawJson),
		}); err != nil {
			return err
		}
		if err := q.DeleteAutomationRunPrompt(ctx, messageID); err != nil {
			return err
		}
		return nil
	})
	return canceled && err == nil, err
}
