package conversation

import (
	"cmp"
	"context"
	"strings"

	ent "clara/ent/cloud"
	"clara/internal/selected/chat/cloud/composer"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
)

type Proposal struct {
	Markdown string
	Before   string
	After    string
}

type MarkdownFence struct {
	Marker, Language string
}

// read returns the active code fence for this line, including both delimiters.
func (f *MarkdownFence) Read(line string) MarkdownFence {
	if len(line) < 3 || line[0] != '`' && line[0] != '~' {
		return *f
	}
	info := strings.TrimLeft(line, line[:1])
	marker := line[:len(line)-len(info)]
	if f.Marker != "" {
		current := *f
		if strings.HasPrefix(marker, f.Marker) && strings.TrimSpace(info) == "" {
			*f = MarkdownFence{}
		}
		return current
	}
	if len(marker) >= 3 {
		f.Marker = marker
		if fields := strings.Fields(info); len(fields) > 0 {
			f.Language = fields[0]
		}
	}
	return *f
}

func MarkdownLine(raw string) string {
	line := strings.TrimLeft(raw, " ")
	if len(raw)-len(line) > 3 || strings.HasPrefix(line, "\t") {
		return ""
	}
	return line
}

// ParseProposal recognizes one standalone block outside Markdown code fences.
func ParseProposal(text string) (Proposal, bool) {
	var start, content, contentEnd, end, offset int
	var fence MarkdownFence
	found, closed := false, false
	for raw := range strings.Lines(text) {
		at := offset
		offset += len(raw)
		line := MarkdownLine(raw)
		if fence.Read(line).Marker != "" {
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

func (s *Service) ApprovePlan(ctx context.Context, account, conversation, message string, selection *composer.ModelSelection) (string, error) {
	return s.ApprovePlanWithDisplayText(ctx, account, conversation, message, "", selection)
}

func (s *Service) ApprovePlanWithDisplayText(ctx context.Context, account, conversation, message, displayText string, selection *composer.ModelSelection) (string, error) {
	if message == "" {
		return "", host.ErrInvalid
	}
	displayText = cmp.Or(strings.TrimSpace(displayText), chatlog.ApprovalCommand)
	return s.send(ctx, account, conversation, displayText, message, "", "user", "", "", nil, nil, nil, true, selection, nil)
}

func requirePendingPlan(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation, key string) error {
	if conversation.Kind != "ordinary" {
		return host.ErrNotOrdinary
	}
	if conversation.Archived {
		return host.ErrArchived
	}
	if !conversation.PlanMode {
		return host.ErrStalePlan
	}
	if err := runevents.EnsureIdle(ctx, tx, conversation.ID); err != nil {
		return err
	}
	pending, err := pendingConversationPlan(ctx, tx.Client(), conversation)
	if err != nil {
		return err
	}
	if pending == nil || pending.ID != key {
		return host.ErrStalePlan
	}
	return nil
}
