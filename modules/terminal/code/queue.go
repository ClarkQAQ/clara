package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
	"clara/pkg/tui"
)

// Manual compaction replaces the session. Keep new inputs in the UI until
// the replacement can accept them together as the next turn.
type compactionQueue struct {
	core.InputQueue
	attachments map[string][]session.Attachment
	interrupted bool
}

func (a *app) inputQueue() core.InputQueue {
	if a.compaction != nil {
		return a.compaction.InputQueue
	}
	if a.conv == nil || a.conv.Session == nil {
		return core.InputQueue{}
	}
	return a.conv.Session.InputQueue()
}

func (a *app) queueDuringCompaction(text string, follow bool) {
	message, err := a.conv.PrepareInput(a.ctx, text, a.attachments)
	if err != nil {
		a.setDraft(text, a.attachments)
		a.notice(err)
		return
	}
	q := a.compaction
	q.Version++
	id := strconv.FormatUint(q.Version, 10)
	q.Pending = append(q.Pending, core.QueuedInput{ID: id, Sequence: q.Version, Message: message, FollowUp: follow})
	q.attachments[id] = a.attachments
	a.attachments = nil
}

func (a *app) finishCompaction(err error) {
	q := a.compaction
	a.compaction = nil
	if a.picker != nil && a.picker.kind == "queue" {
		a.picker = nil
	}
	var inputs []session.Cell
	for _, item := range q.Pending {
		inputs = append(inputs, promptCell(session.Text(item.Message), q.attachments[item.ID]))
	}
	if q.interrupted || errors.Is(err, context.Canceled) {
		a.view.message("notice", "Interrupted")
	} else if err != nil {
		a.notice(err)
	} else if len(inputs) > 0 {
		a.startTurn(inputs, "", a.mode == prompt.Plan, false, func(ctx context.Context) (*core.Run, error) {
			return a.conv.StartQueued(ctx, a.mode, q.Pending)
		})
		if a.run != nil {
			return
		}
	}
	a.prependInputs(inputs)
}

func queueText(item core.QueuedInput) string {
	text := session.Text(item.Message)
	if meta := item.Message.Metadata; meta != nil && meta.QuestionID != "" {
		return questiontool.ParseReplies(text).Display()
	}
	if text == "" {
		return "[attachment]"
	}
	return text
}

func queueLabel(item core.QueuedInput) string {
	mode := "Pending steering"
	if item.FollowUp {
		mode = "Follow-up queued"
	}
	return fmt.Sprintf("%s #%d · %s", mode, item.Sequence, queueText(item))
}

func (a *app) queueRows() []string {
	var rows []string
	for _, item := range a.inputQueue().Pending {
		images := 0
		for _, part := range item.Message.Content {
			if file, ok := model.AsMessagePart[model.FilePart](part); ok && strings.HasPrefix(file.MediaType, "image/") {
				images++
			}
		}
		label := tui.Truncate("  "+tui.SingleLine(queueLabel(item)), a.view.Width)
		spans := a.view.promptSpans(label, images)
		rows = append(rows, a.view.HighlightRow(tui.Row{Text: label, End: len(label)}, spans, tui.Dim))
	}
	return rows
}

func (a *app) queueCommand(command, arg string) {
	q := a.inputQueue()
	if command == "/queue" {
		if len(q.Pending) == 0 {
			a.hint = "No pending messages"
			return
		}
		p := &picker{kind: "queue", title: "Edit pending message"}
		for _, item := range q.Pending {
			p.items = append(p.items, choice{id: item.ID, label: queueLabel(item)})
		}
		a.picker = p
		return
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(arg, "#"), 10, 64)
	for _, item := range q.Pending {
		if err == nil && n == item.Sequence {
			a.restoreInput(item, q.Version)
			return
		}
	}
	a.hint = "Choose a pending message number from /queue"
}

func (a *app) restoreReturnedInputs() {
	if a.picker != nil && a.picker.kind == "queue" {
		a.picker = nil
	}
	if a.conv == nil || a.conv.Session == nil {
		return
	}
	q := a.conv.Session.InputQueue()
	for _, item := range slices.Backward(q.Returned) {
		if !a.restoreInput(item, q.Version) {
			return
		}
		q.Version++
	}
}

func (a *app) restoreInput(item core.QueuedInput, version uint64) bool {
	if q := a.compaction; q != nil {
		q.Pending = slices.DeleteFunc(q.Pending, func(input core.QueuedInput) bool { return input.ID == item.ID })
		a.prependDraft(session.Text(item.Message), q.attachments[item.ID])
		delete(q.attachments, item.ID)
		return true
	}
	files, err := a.conv.Store.InputAttachments(item.Message)
	if err != nil {
		a.notice(err)
		return false
	}
	if _, err := a.conv.Session.Withdraw(a.ctx, item.ID, version); err != nil {
		a.notice(err)
		return false
	}
	if meta := item.Message.Metadata; meta != nil && meta.QuestionID != "" {
		a.syncQuestions(true, false)
		if form := a.questionForms[meta.QuestionID]; form != nil {
			for i, question := range form.request.Items {
				for _, reply := range questiontool.ParseReplies(session.Text(item.Message)) {
					if question.ID == reply.QuestionItemID {
						form.drafts[i].notes.replace(reply.Answer)
						form.drafts[i].answered = true
					}
				}
			}
		}
		return true
	}
	a.prependDraft(session.Text(item.Message), files)
	return true
}

func (a *app) prependDraft(text string, files []session.Attachment) {
	current := a.editor
	a.setDraft(text, files)
	a.editor.appendDraft(current)
	a.syncDraftImages()
}

func (a *app) prependInputs(inputs []session.Cell) {
	for _, cell := range slices.Backward(inputs) {
		a.prependDraft(cell.Text, cell.Attachments)
	}
}

func (a *app) showDeliveredInputs(event core.Event) {
	if a.picker != nil && a.picker.kind == "queue" {
		a.picker = nil
	}
	var ids []string
	if event.Truncated || json.Unmarshal(event.Data, &ids) != nil {
		a.resyncNeeded = true
		return
	}
	turn := a.conv.Store.ActiveTurn()
	if turn == nil || turn.ID != event.RunID {
		last, err := a.conv.Store.ReadTurn(a.conv.Store.TurnCount() - 1)
		if err != nil || last.ID != event.RunID {
			a.resyncNeeded = true
			return
		}
		turn = &last
	}
	a.flushStream()
	for _, cell := range displayCells(*turn) {
		if cell.SubmissionID != "" && slices.Contains(ids, cell.SubmissionID) {
			if a.view.cell(cell) {
				a.reflow = true
			}
		}
	}
}
