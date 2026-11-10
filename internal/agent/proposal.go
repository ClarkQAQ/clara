package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"clara-cloud/internal/db/query"
)

type Proposal struct {
	Markdown string
	Before   string
	After    string
}

// ParseProposal recognizes one standalone block outside Markdown code fences.
func ParseProposal(text string) (Proposal, bool) {
	var start, content, contentEnd, end, offset, fenceWidth int
	var fence byte
	found, closed := false, false
	for _, raw := range strings.SplitAfter(text, "\n") {
		at := offset
		offset += len(raw)
		line := strings.TrimLeft(raw, " ")
		if len(raw)-len(line) > 3 || line == "" || line[0] == '\t' {
			continue
		}
		if line[0] == '`' || line[0] == '~' {
			width := len(line) - len(strings.TrimLeft(line, string(line[0])))
			if fence == 0 && width >= 3 {
				fence, fenceWidth = line[0], width
				continue
			}
			if fence == line[0] && width >= fenceWidth && strings.TrimSpace(line[width:]) == "" {
				fence = 0
				continue
			}
		}
		if fence != 0 {
			continue
		}
		switch strings.TrimSpace(line) {
		case "<proposed_plan>":
			if found {
				return Proposal{}, false
			}
			found, start, content = true, at, offset
		case "</proposed_plan>":
			if !found || closed {
				return Proposal{}, false
			}
			closed, end = true, offset
			if strings.TrimSpace(text[content:at]) == "" {
				return Proposal{}, false
			}
			contentEnd = at
		}
	}
	if !closed {
		return Proposal{}, false
	}
	return Proposal{Markdown: strings.TrimSpace(text[content:contentEnd]),
		Before: strings.TrimSpace(text[:start]), After: strings.TrimSpace(text[end:])}, true
}

func approvalMessageID(conversation, message string) string {
	return fmt.Sprintf("%s:approval:%x", conversation, sha256.Sum256([]byte(message)))
}

func (s *Service) ApprovePlan(ctx context.Context, account, conversation, message string, selection *ModelSelection) (string, error) {
	if message == "" {
		return "", ErrInvalid
	}
	return s.send(ctx, account, conversation, "是的，实施此计划", message, "", "user", "", "", nil, nil, true, selection)
}

func approveLatestPlan(ctx context.Context, tx *sql.Tx, conversation query.Conversation, message string) error {
	if conversation.Kind != "ordinary" {
		return ErrNotOrdinary
	}
	if conversation.Archived != 0 {
		return ErrArchived
	}
	if conversation.PlanMode == 0 {
		return ErrStalePlan
	}
	if err := ensureIdle(ctx, tx, conversation.ID); err != nil {
		return err
	}
	var body string
	err := tx.QueryRowContext(ctx, `SELECT m.body FROM messages m JOIN turns t ON t.id=m.turn_id AND t.conversation_id=m.conversation_id
	WHERE m.id=? AND m.conversation_id=? AND m.role='assistant' AND t.state='completed' AND t.plan_mode=1
	AND m.sequence=(SELECT max(sequence) FROM messages WHERE conversation_id=?)`, message, conversation.ID, conversation.ID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStalePlan
	}
	if err != nil {
		return err
	}
	if _, ok := ParseProposal(body); !ok {
		return ErrStalePlan
	}
	_, err = tx.ExecContext(ctx, "UPDATE conversations SET plan_mode=0 WHERE id=?", conversation.ID)
	return err
}

func (s *Service) SetMessageFeedback(ctx context.Context, account, conversation, message string, disliked bool) error {
	body, err := json.Marshal(struct {
		ID       string `json:"id"`
		Disliked bool   `json:"disliked"`
	}{message, disliked})
	if err != nil {
		return err
	}
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE messages SET disliked=?
		WHERE id=? AND conversation_id=? AND role='assistant' AND EXISTS
		(SELECT 1 FROM conversations WHERE id=? AND account_id=? AND kind='ordinary')`, disliked, message, conversation, conversation, account)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return sql.ErrNoRows
		}
		return insertEvent(ctx, tx, conversation, "", "feedback", string(body))
	})
}
