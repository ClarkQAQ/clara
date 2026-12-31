package coding

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	sessiontool "clara/pkg/tool/session"
	"clara/pkg/util/errs"
)

func inputMode(m session.Meta) prompt.Mode {
	if m.PlanMode != nil && *m.PlanMode {
		return prompt.Plan
	}
	return prompt.Execute
}

func sessionRunReceipt(run *core.Run, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "started", "turn_id": run.ID}, nil
}

func (c *Conversation) sendSessionInput(ctx context.Context, source string, in sessiontool.Input) (any, error) {
	meta := c.Store.Meta()
	mode := inputMode(meta)
	if in.QueueAction != "" {
		return nil, errors.New("paused queue clearing is a Cloud personal assistant operation")
	}
	switch in.PlanAction {
	case "approve":
		return sessionRunReceipt(c.ApprovePlan(ctx, "", in.MessageID))
	case "resume":
		return sessionRunReceipt(c.ResumePlan(ctx, in.MessageID))
	case "discard":
		return map[string]string{"status": "discarded"}, c.DiscardPlan(in.MessageID)
	case "revise":
		if meta.PendingPlan == nil || meta.PendingPlan.ID != in.MessageID {
			return nil, errs.ErrConflict
		}
		mode = prompt.Plan
	}
	run := c.activeSessionRun()
	if in.UserInput != nil || len(in.SkippedQuestionIDs) > 0 {
		pending, err := questionSubmission(c.Store, appwire.QuestionSubmission{ID: in.TurnID, Answers: in.UserInput})
		if err != nil {
			return nil, err
		}
		if len(in.UserInput) == 0 {
			return map[string]string{"status": "skipped"}, c.Store.SkipQuestions(pending.ID)
		}
		message := pending.Answer(in.UserInput)
		if run != nil {
			return map[string]string{"status": "steered", "turn_id": run.ID}, run.Steer(message)
		}
		return sessionRunReceipt(c.StartAnswer(ctx, mode, pending, message))
	}
	header := "[session=" + source + "]"
	if in.ReplyTo != "" {
		if _, err := session.HistoryTurn(ctx, c.Host.Config.Home, in.ID, in.ReplyTo); err != nil {
			return nil, fmt.Errorf("reply_to: %w", err)
		}
		header += " [reply_to=" + in.ReplyTo + "]"
	}
	text := header + "\n" + in.Text
	var images []session.Attachment
	for _, path := range in.Attachments {
		if imageExtension(path) {
			image, err := LoadAttachment(ctx, c.Host.Config.Home, c.Workspace.Cwd, path, c.ImageLimits())
			if err != nil {
				return nil, err
			}
			images = append(images, image)
		} else {
			info, err := os.Stat(path)
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, errors.New("attachment must be a file")
			}
			text += "\nAttachment: " + path
		}
	}
	if run != nil {
		follow := in.Mode != "steer"
		if _, err := c.QueueAttachments(ctx, run, text, follow, images); err == nil {
			status := "steered"
			if follow {
				status = "queued"
			}
			return map[string]string{"status": status, "turn_id": run.ID}, nil
		} else if !errors.Is(err, errs.ErrConflict) || c.activeSessionRun() != nil {
			return nil, err
		}
	}
	return sessionRunReceipt(c.StartWithAttachments(ctx, mode, strings.TrimSpace(text), images))
}

func (c *Conversation) changeSessionQueue(ctx context.Context, in sessiontool.Input) (any, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	version := uint64(in.QueueVersion)
	switch in.QueueAction {
	case "remove":
		if _, err := c.Session.Withdraw(ctx, in.MessageID, version); err != nil {
			return nil, err
		}
	case "resume", "steer":
		id := ""
		if in.QueueAction == "steer" {
			id = in.MessageID
		}
		if c.Session.Active() != nil {
			if id == "" {
				return nil, errs.ErrBusy
			}
			if err := c.Session.SteerQueued(ctx, id, version); err != nil {
				return nil, err
			}
			break
		}
		if err := c.ensureModel(ctx); err != nil {
			return nil, err
		}
		mode := inputMode(c.Store.Meta())
		if mode == prompt.Plan {
			ctx = session.WithPlanning(ctx)
		}
		ctx = core.WithToolLimits(ctx, c.Host.toolLimits(c.Store))
		if _, err := c.Session.StartReturned(ctx, c.Call(mode), id, version); err != nil {
			return nil, err
		}
	}
	return c.acpQueue()
}
