package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	entsql "entgo.io/ent/dialect/sql"
)

type Proposal struct {
	Markdown string
	Before   string
	After    string
}

const (
	defaultApprovalText     = "Yes, implement this plan"
	legacyApprovalText      = "\u662f\u7684\uff0c\u5b9e\u65bd\u6b64\u8ba1\u5212"
	approvedPlanInstruction = "Implement the following approved plan:\n\n"
)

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

func legacyApprovalMessageID(conversation, message string) string {
	return fmt.Sprintf("%s:approval:%x", conversation, sha256.Sum256([]byte(message)))
}

func (s *Service) ApprovePlan(ctx context.Context, account, conversation, message string, selection *ModelSelection) (string, error) {
	return s.ApprovePlanWithDisplayText(ctx, account, conversation, message, "", selection)
}

func (s *Service) ApprovePlanWithDisplayText(ctx context.Context, account, conversation, message, displayText string, selection *ModelSelection) (string, error) {
	if message == "" {
		return "", ErrInvalid
	}
	displayText = strings.TrimSpace(displayText)
	if displayText == "" {
		displayText = defaultApprovalText
	}
	return s.send(ctx, account, conversation, displayText, message, "", "user", "", "", nil, nil, nil, true, selection, nil)
}

func approveLatestPlan(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation, key string) error {
	if conversation.Kind != "ordinary" {
		return ErrNotOrdinary
	}
	if conversation.Archived {
		return ErrArchived
	}
	if !conversation.PlanMode {
		return ErrStalePlan
	}
	if err := ensureIdle(ctx, tx, conversation.ID); err != nil {
		return err
	}
	latest, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation.ID)).
		Order(message.ByID(entsql.OrderDesc())).First(ctx)
	if ent.IsNotFound(err) {
		return ErrStalePlan
	}
	if err != nil {
		return err
	}
	if latest.Key != key || latest.Role != "assistant" {
		return ErrStalePlan
	}
	_, err = tx.Run.Query().Where(run.IDEQ(latest.TurnID), run.ConversationIDEQ(conversation.ID),
		run.KindEQ(run.KindOrdinary), run.StateEQ(run.StateCompleted), run.PlanModeEQ(true)).OnlyID(ctx)
	if ent.IsNotFound(err) {
		return ErrStalePlan
	}
	if err != nil {
		return err
	}
	if _, ok := ParseProposal(latest.Body); !ok {
		return ErrStalePlan
	}
	err = tx.Conversation.UpdateOneID(conversation.ID).SetPlanMode(false).Exec(ctx)
	return err
}
