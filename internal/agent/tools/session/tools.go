// Package session translates shared session operations into Cloud requests.
package session

import (
	"context"
	"errors"
	"slices"
	"strings"

	"clara/pkg/tool"
	"clara/pkg/tool/session"
	"clara/pkg/tool/subagent"
)

type Request struct {
	Action, ID, Title, Text                         string
	Mode, ReplyTo, TurnID, MessageID, QueueAction   string
	Cwd, ModelAlias, RuntimeMode, Effort, ProjectID *string
	Pinned, Enabled                                 *bool
	Before, QuestionSequence, QueueVersion          int64
	Answers                                         map[string]string
	Attachments, SkippedQuestionIDs                 []string
	Sources                                         []subagent.DecisionSource
	Acceptance                                      []string
	Supersedes, Rework                              string
}

func (in Request) ValidationError() string {
	switch in.Action {
	case "restore", "delete", "approve_plan", "revise_plan", "resume_plan", "discard_plan", "change_queue", "queue", "stop", "send", "answer", "archive", "inspect", "configure":
		if in.ID == "" {
			return "Provide the target session id."
		}
	}
	switch in.Action {
	case "send":
		if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
			return "Provide nonempty text or at least one attachment."
		}
		if in.QueueAction != "" && in.Mode != "steer" {
			return "queue_action requires mode=steer."
		}
	case "approve_plan", "revise_plan", "resume_plan", "discard_plan":
		if in.MessageID == "" {
			return "plan_action requires the plan message_id."
		}
		if in.Action == "revise_plan" && strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
			return "plan_action=revise requires text or attachments describing the changes."
		}
	case "change_queue":
		if !slices.Contains([]string{"resume", "steer", "remove"}, in.QueueAction) {
			return "Use queue_action=resume, steer or remove."
		}
		if in.QueueAction != "resume" && in.MessageID == "" {
			return "Use the queued message_id for steer or remove."
		}
	}
	if in.Rework != "" && in.Supersedes == "" {
		return "rework requires supersedes (the original dispatch_id)."
	}
	return ""
}

func Tools(current string, role session.Role, list func(context.Context, session.Input) (any, error), run func(context.Context, string, Request) (any, error)) []tool.Tool {
	return session.Tools(role, func(ctx context.Context, op string, in session.Input, call string) (any, error) {
		if op == "list" {
			return list(ctx, in)
		}
		if in.ID != "" && in.ID == current {
			return nil, errors.New("select another session")
		}
		req := Request{
			Action: op, ID: in.ID, Title: in.Title, Text: in.Text, ProjectID: in.ProjectID, Cwd: in.Cwd,
			ModelAlias: in.ModelAlias, Effort: in.Effort, RuntimeMode: in.RuntimeMode,
			Pinned: in.Pinned, Enabled: in.PlanMode, Before: in.Before, Mode: in.Mode,
			ReplyTo: in.ReplyTo, Attachments: in.Attachments, TurnID: in.TurnID, MessageID: in.MessageID,
			QuestionSequence: in.QuestionSequence, Answers: in.UserInput, SkippedQuestionIDs: in.SkippedQuestionIDs,
			QueueAction: in.QueueAction, QueueVersion: in.QueueVersion,
		}
		switch op {
		case "make":
			req.Action = "create"
		case "config":
			req.Action = "inspect"
		case "answer":
			req.Action = "recent_answers"
		case "send":
			if in.PlanAction != "" {
				req.Action = in.PlanAction + "_plan"
			} else if in.UserInput != nil || len(in.SkippedQuestionIDs) > 0 {
				req.Action = "answer"
			}
		case "queue":
			if in.QueueAction != "" {
				req.Action = "change_queue"
			}
		case "archive":
			if in.Archived == nil {
				return nil, errors.New("archive requires archived")
			}
			if !*in.Archived {
				req.Action = "restore"
			}
		case "remove":
			req.Action = "delete"
		}
		return run(ctx, call, req)
	})
}
