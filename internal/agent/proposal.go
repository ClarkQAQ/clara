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
	proposalBody, err := query.New(tx).AgentLatestPlanProposal(ctx, query.AgentLatestPlanProposalParams{MessageID: message, ConversationID: conversation.ID})
	if err == nil {
		body = proposalBody
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStalePlan
	}
	if err != nil {
		return err
	}
	if _, ok := ParseProposal(body); !ok {
		return ErrStalePlan
	}
	err = query.New(tx).DisableAgentPlanMode(ctx, conversation.ID)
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
		if _, err := mutableConversation(ctx, query.New(tx), account, conversation); err != nil {
			return err
		}
		count, err := query.New(tx).UpdateAgentMessageFeedback(ctx, query.UpdateAgentMessageFeedbackParams{Disliked: flag(disliked), MessageID: message, ConversationID: conversation, AccountID: account})
		if err != nil {
			return err
		}
		if count == 0 {
			return sql.ErrNoRows
		}
		return insertEvent(ctx, tx, conversation, "", "feedback", string(body))
	})
}
