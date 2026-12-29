package coding

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	session "clara/internal/store/code"
	wire "clara/pkg/appwire"
	claraimage "clara/pkg/tool/fs/image"
)

func attachmentView(a session.Attachment) wire.Attachment {
	return a.Reference()
}

func attachmentsView(items []session.Attachment) []wire.Attachment {
	var out []wire.Attachment
	for _, item := range items {
		out = append(out, attachmentView(item))
	}
	return out
}

func activityView(a session.ToolActivity) *wire.Activity {
	var started, finished int64
	if !a.Started.IsZero() {
		started = a.Started.UnixMilli()
	}
	if !a.Finished.IsZero() {
		finished = a.Finished.UnixMilli()
	}
	return &wire.Activity{
		Group: a.Group, CallID: a.CallID, ParentToolCallID: a.ParentToolCallID, ScriptID: a.ScriptID, CallCount: a.CallCount,
		OutputKnown: a.OutputKnown, OutputBytes: a.OutputBytes, OutputIncomplete: a.OutputIncomplete,
		OutputSaveError: a.OutputSaveError, OutputStreamError: a.OutputStreamError,
		StartedAt: started, FinishedAt: finished, DurationMS: a.DurationMS,
		ID: a.Key(), Name: a.Name, Title: a.Title, Detail: a.Detail, Args: a.Arguments,
		Output: a.Output, Error: a.Error, Status: a.Status, ExitCode: a.ExitCode, Omitted: a.Omitted,
	}
}

func turnView(t session.Turn, redact func(string) string) wire.Turn {
	status := t.Status
	if status == "" {
		status = "completed"
	}
	out := wire.Turn{RuntimeMode: t.RuntimeMode, ID: t.ID, Prompt: t.Prompt, Planning: t.Planning, Status: status, Cells: []wire.Cell{}, Attachments: attachmentsView(t.Attachments)}
	out.PlanDurationMS = t.PlanDurationMS
	if !t.StartedAt.IsZero() && !t.FinishedAt.IsZero() {
		out.DurationMS = new(max(0, t.FinishedAt.Sub(t.StartedAt).Milliseconds()))
	}
	for _, c := range t.Cells {
		if c.ThoughtLocal || c.Kind == session.ContextCompactedKind || c.Kind == session.ChecklistKind {
			continue
		}
		cell := wire.Cell{SubmissionID: c.SubmissionID, SubmissionMode: c.SubmissionMode, InputTurnID: c.InputTurnID, Kind: c.Kind, Text: c.Text, Attachments: attachmentsView(c.Attachments)}
		if c.Tool != nil {
			cell.Tool = activityView(*c.Tool)
		}
		if c.Kind == "error" {
			out.Status = "failed"
			if redact != nil {
				cell.Text = redact(cell.Text)
			}
		}
		if c.Kind == "notice" && (c.Text == "Interrupted" || strings.HasPrefix(c.Text, "Previous run interrupted")) {
			out.Status = "cancelled"
		}
		out.Cells = append(out.Cells, cell)
	}
	return out
}

func sessionView(meta session.Meta) wire.Session {
	return wire.Session{
		ID: meta.ID, Root: meta.Project, Cwd: meta.Cwd, Title: meta.FirstPrompt,
		Updated:   meta.Updated.Format(time.RFC3339Nano),
		Selection: meta.Selection(),
		PlanMode:  meta.PlanMode,
	}
}

func (h Host) acpHistory(ctx context.Context, req wire.Request) (wire.History, error) {
	result := wire.History{Turns: []wire.Turn{}}
	meta, turns, before, err := session.HistoryPage(ctx, h.Config.Home, req.SessionID, req.Before)
	if err != nil {
		return result, err
	}
	slices.Reverse(turns)
	result = historyView(meta.Meta, nil, before)
	result.ModelChanges = meta.ModelChanges
	for _, turn := range turns {
		result.Turns = append(result.Turns, turnView(turn, h.Config.Redact))
	}
	return result, nil
}

func historyView(meta session.Meta, turns []wire.Turn, before int) wire.History {
	if turns == nil {
		turns = []wire.Turn{}
	}
	return wire.History{Session: sessionView(meta), Turns: turns, Before: before, AttachmentRead: true,
		Pending: new(meta.Pending()), Plan: planView(meta.Plan), PendingPlan: planView(meta.PendingPlan)}
}

func planView(plan *session.Plan) *wire.PlanWorkflow {
	if plan == nil {
		return nil
	}
	view := &wire.PlanWorkflow{ID: plan.ID, ProposalTurnID: plan.ID, Status: plan.Status,
		Objective: plan.Objective, Summary: plan.Summary}
	if plan.DurationMS != nil {
		view.DurationMS = new(plan.ExecutionDuration(time.Now()).Milliseconds())
	}
	return view
}

func turnImage(turn *session.Turn, hash string) (session.Attachment, bool) {
	match := func(a session.Attachment) bool { return a.Hash == hash }
	if index := slices.IndexFunc(turn.Attachments, match); index >= 0 {
		return turn.Attachments[index], true
	}
	for _, cell := range turn.Cells {
		if index := slices.IndexFunc(cell.Attachments, match); index >= 0 {
			return cell.Attachments[index], true
		}
	}
	return session.Attachment{}, false
}

func (h Host) acpReadImage(req wire.Request, turn *session.Turn) (wire.AttachmentChunk, error) {
	if len(req.Attachments) != 1 || req.Offset < 0 {
		return wire.AttachmentChunk{}, errors.New("invalid image request")
	}
	item := session.Attachment{Hash: req.Attachments[0].Hash}
	chunkSize := 256 << 10
	if turn != nil {
		var found bool
		item, found = turnImage(turn, item.Hash)
		if !found {
			return wire.AttachmentChunk{}, errors.New("image is not in this turn")
		}
		// Allow for base64 expansion in the ACP response.
		chunkSize = 4 << 20
	}
	file, err := item.File(h.Config.Home)
	if err != nil {
		return wire.AttachmentChunk{}, err
	}
	if turn != nil && req.Kind == "thumbnail" {
		// Historical attachments were normalized when saved, possibly with a larger model budget.
		view, err := claraimage.Normalize(file.Data, file.Filename, claraimage.Options{
			MaxBytes:     max(claraimage.DefaultMaxBytes, int64(len(file.Data))),
			MaxPixels:    max(claraimage.DefaultMaxPixels, int64(item.Width)*int64(item.Height)),
			MaxDimension: 224,
		})
		if err != nil {
			return wire.AttachmentChunk{}, err
		}
		file.Data, file.MediaType = view.Data, view.MIME
	}
	if req.Offset > len(file.Data) {
		return wire.AttachmentChunk{}, errors.New("invalid image offset " + strconv.Itoa(req.Offset))
	}
	end := min(req.Offset+chunkSize, len(file.Data))
	next := end
	if end == len(file.Data) {
		next = -1
	}
	return wire.AttachmentChunk{Data: base64.StdEncoding.EncodeToString(file.Data[req.Offset:end]), Next: next, MediaType: file.MediaType}, nil
}
