package terminal

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	session "clara/internal/store/code"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func queueText(item core.QueuedInput) string {
	text := session.Text(item.Message)
	if meta := item.Message.Metadata; meta != nil && meta.QuestionID != "" {
		return tool.ParseQuestionReplies(text).Display()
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
	if a.conv == nil || a.conv.Session == nil {
		return nil
	}
	var rows []string
	for _, item := range a.conv.Session.InputQueue().Pending {
		images := 0
		for _, part := range item.Message.Content {
			if file, ok := model.AsMessagePart[model.FilePart](part); ok && strings.HasPrefix(file.MediaType, "image/") {
				images++
			}
		}
		label := truncate("  "+singleLine(queueLabel(item)), a.view.width)
		spans := a.view.promptSpans(label, images)
		rows = append(rows, a.view.inlineRow(row{text: label, end: len(label)}, spans, dim))
	}
	return rows
}

func (a *app) queueCommand(command, arg string) {
	q := a.conv.Session.InputQueue()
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
				for _, reply := range tool.ParseQuestionReplies(session.Text(item.Message)) {
					if question.ID == reply.QuestionItemID {
						form.drafts[i].notes.replace(reply.Answer)
						form.drafts[i].answered = true
					}
				}
			}
		}
		return true
	}
	current := a.editor
	a.setDraft(session.Text(item.Message), files)
	a.editor.appendDraft(current)
	a.syncDraftImages()
	return true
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
