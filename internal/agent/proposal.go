package agent

import (
	"context"
	"strings"

	"clara/internal/db/ent"
)

type Proposal struct {
	Markdown string
	Before   string
	After    string
}

const (
	approvalCommand         = "Please implement the plan."
	defaultApprovalText     = "Yes, implement this plan"
	approvedPlanInstruction = "Implement the following approved plan:\n\n"
)

type markdownFence struct {
	marker, language string
}

// read returns the active code fence for this line, including both delimiters.
func (f *markdownFence) read(line string) markdownFence {
	if len(line) < 3 || line[0] != '`' && line[0] != '~' {
		return *f
	}
	info := strings.TrimLeft(line, line[:1])
	marker := line[:len(line)-len(info)]
	if f.marker != "" {
		current := *f
		if strings.HasPrefix(marker, f.marker) && strings.TrimSpace(info) == "" {
			*f = markdownFence{}
		}
		return current
	}
	if len(marker) >= 3 {
		f.marker = marker
		if fields := strings.Fields(info); len(fields) > 0 {
			f.language = fields[0]
		}
	}
	return *f
}

func markdownLine(raw string) string {
	line := strings.TrimLeft(raw, " ")
	if len(raw)-len(line) > 3 || strings.HasPrefix(line, "\t") {
		return ""
	}
	return line
}

// ParseProposal recognizes one standalone block outside Markdown code fences.
func ParseProposal(text string) (Proposal, bool) {
	var start, content, contentEnd, end, offset int
	var fence markdownFence
	found, closed := false, false
	for raw := range strings.Lines(text) {
		at := offset
		offset += len(raw)
		line := markdownLine(raw)
		if fence.read(line).marker != "" {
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

func (s *Service) ApprovePlan(ctx context.Context, account, conversation, message string, selection *ModelSelection) (string, error) {
	return s.ApprovePlanWithDisplayText(ctx, account, conversation, message, "", selection)
}

func (s *Service) ApprovePlanWithDisplayText(ctx context.Context, account, conversation, message, displayText string, selection *ModelSelection) (string, error) {
	if message == "" {
		return "", ErrInvalid
	}
	displayText = strings.TrimSpace(displayText)
	if displayText == "" {
		displayText = approvalCommand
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
	pending, err := pendingConversationPlan(ctx, tx.Client(), conversation)
	if err != nil {
		return err
	}
	if pending == nil || pending.ID != key {
		return ErrStalePlan
	}
	return nil
}
