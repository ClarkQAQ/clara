package terminal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/tui"
	"clara/pkg/util/errs"
)

const noneOfTheAbove = "None of the above"

type questionDraft struct {
	selected                    int
	notes                       editor
	keepNotesOpen               bool
	answered, skipped, explicit bool
}

type questionForm struct {
	request    wire.QuestionSet
	pending    session.PendingQuestion
	answers    map[string]string
	hidden     bool
	drafts     []questionDraft
	index      int
	notesMode  bool
	noteWidth  int
	validation string
	helpText   func(string) string
}

func newQuestionForm(request wire.QuestionSet) *questionForm {
	return &questionForm{request: request, drafts: make([]questionDraft, len(request.Items))}
}

func questionOptions(item wire.Question) []wire.QuestionOption {
	options := append([]wire.QuestionOption{}, item.Options...)
	for _, option := range options {
		if strings.EqualFold(option.Label, noneOfTheAbove) {
			return options
		}
	}
	if len(options) > 0 {
		options = append(options, wire.QuestionOption{Label: noneOfTheAbove, Description: "Optionally, add details in notes (tab)."})
	}
	return options
}

func (q *questionForm) editingNotes() bool {
	return q.notesMode && len(q.request.Items[q.index].Options) > 0
}

func (q *questionForm) layout(p *painter) tui.Layout {
	return q.layoutWithin(p, p.ContentHeight())
}

func (q *questionForm) layoutWithin(p *painter, height int) tui.Layout {
	item, draft := q.request.Items[q.index], &q.drafts[q.index]
	unanswered := 0
	for _, answer := range q.drafts {
		if !answer.answered && !answer.skipped {
			unanswered++
		}
	}
	marginWidth := min(2, max(0, (p.Width-1)/2))
	margin := strings.Repeat(" ", marginWidth)
	width := max(1, p.Width-2*marginWidth)
	lines := []string{margin + p.Style(tui.Dim, tui.Truncate(fmt.Sprintf("Question %d/%d (%d unanswered)", q.index+1, len(q.drafts), unanswered), width))}
	for _, row := range tui.Wrap(tui.Clean(item.Text), width) {
		lines = append(lines, margin+p.Style(tui.Accent, tui.Truncate(row.Text, width)))
		if len(lines) >= max(2, height/3) {
			break
		}
	}
	options := questionOptions(item)
	if q.helpText != nil && len(options) > 0 {
		last := &options[len(options)-1]
		if last.Description == "Optionally, add details in notes (tab)." {
			if hint := q.helpText("tab"); hint != "" {
				last.Description = "Optionally, add details in notes (" + hint + ")."
			} else {
				last.Description = "Optionally, add details in notes."
			}
		}
	}
	var optionLines []string
	selectedStart, selectedEnd := 0, 0
	labelWidth := 12
	for _, option := range options {
		labelWidth = max(labelWidth, tui.Width(tui.SingleLine(option.Label)))
	}
	labelWidth = min(labelWidth, 30, max(8, width/2))
	for i, option := range options {
		style, prefix := "", "  "
		if i == draft.selected {
			style, prefix, selectedStart = tui.Accent+tui.Bold, "› ", len(optionLines)
		}
		label := fmt.Sprintf("%d. %s", i+1, tui.SingleLine(option.Label))
		if width >= 55 {
			label = tui.Truncate(label, labelWidth+3)
			descriptions := tui.Wrap(tui.Clean(option.Description), max(1, width-labelWidth-7))
			for j, row := range descriptions {
				left := strings.Repeat(" ", labelWidth+5)
				rightStyle := tui.Dim
				if i == draft.selected {
					rightStyle = tui.Accent + tui.Bold
				}
				if j == 0 {
					left = prefix + label + strings.Repeat(" ", max(0, labelWidth+3-tui.Width(label)))
				}
				optionLines = append(optionLines, margin+p.Style(style, left)+"  "+p.Style(rightStyle, tui.Truncate(row.Text, max(1, width-labelWidth-7))))
			}
		} else {
			for j, row := range tui.Wrap(label, max(1, width-2)) {
				lead := "  "
				if j == 0 {
					lead = prefix
				}
				optionLines = append(optionLines, margin+p.Style(style, tui.Truncate(lead+row.Text, width)))
			}
			if option.Description != "" {
				descriptionStyle := tui.Dim
				if i == draft.selected {
					descriptionStyle = style
				}
				for _, row := range tui.Wrap(tui.Clean(option.Description), max(1, width-4)) {
					optionLines = append(optionLines, margin+p.Style(descriptionStyle, tui.Truncate("    "+row.Text, width)))
				}
			}
		}
		if i == draft.selected {
			selectedEnd = len(optionLines)
		}
	}
	var notes tui.Layout
	notesFocused := q.notesMode || len(options) == 0
	showNotes := notesFocused || (height > 1 && draft.keepNotesOpen)
	if showNotes {
		prefix := margin + inputPrefix(p.Width-marginWidth)
		q.noteWidth = max(1, p.Width-tui.Width(prefix))
		placeholder := "Add notes"
		if len(options) == 0 {
			placeholder = "Type your answer"
		}
		notes = p.inputLayoutWithPrefix(draft.notes, placeholder, max(1, min(4, height/3)), prefix)
		if !notesFocused {
			notes.Cursor = nil
		}
	}
	remaining := height - len(notes.Rows)
	optionMinimum := min(1, len(optionLines))
	footer := q.footer(p, margin, width, min(max(1, height/4), max(0, remaining-min(2, len(lines))-optionMinimum)))
	remaining -= len(footer)
	if len(notes.Rows) > 0 && remaining >= len(lines)+optionMinimum+2 {
		border := margin + p.Style(tui.Dim, strings.Repeat("─", p.Width-marginWidth))
		notes = notes.Prepend([]string{border})
		notes.Rows = append(notes.Rows, border)
		remaining -= 2
	}
	lines = lines[:min(len(lines), max(0, remaining-optionMinimum))]
	if len(optionLines) > 0 && remaining-len(lines) > 1 {
		lines = append(lines, "")
	}
	if available := remaining - len(lines); available > 0 && len(optionLines) > 0 {
		start := max(0, min(selectedStart, selectedEnd-available))
		lines = append(lines, optionLines[start:min(len(optionLines), start+available)]...)
	}
	view := tui.Layout{Rows: lines}
	view.Append(notes)
	view.Rows = append(view.Rows, footer...)
	return view
}

func (q *questionForm) footer(p *painter, margin string, width, limit int) []string {
	if limit == 0 {
		return nil
	}
	hint := "tab to add notes | ctrl-s to skip | esc to hide"
	switch {
	case q.editingNotes():
		hint = "tab or esc to clear notes"
	case len(q.request.Items[q.index].Options) == 0:
		hint = "ctrl-s to skip | esc to hide"
	}
	if len(q.drafts) > 1 && !q.notesMode {
		hint += " | ←/→ questions"
	}
	submit := "enter to submit answer"
	if q.helpText != nil {
		hint, submit = q.helpText(hint), q.helpText(submit)
	}
	if hint != "" && submit != "" {
		hint += " | "
	}
	if q.validation != "" {
		hint, submit = "", q.validation
	}
	var footer []string
	for _, row := range tui.Wrap(hint+submit, width) {
		if row.Text == "" {
			break
		}
		split := min(max(0, len(hint)-row.Start), len(row.Text))
		left := tui.Truncate(row.Text[:split], width)
		right := tui.Truncate(row.Text[split:], width-tui.Width(left))
		footer = append(footer, margin+p.Style(tui.Dim, left)+p.Style(tui.Accent, right))
		if len(footer) == limit {
			break
		}
	}
	return footer
}

func (q *questionForm) advance(skipped bool) bool {
	draft := &q.drafts[q.index]
	draft.skipped, draft.answered = skipped, !skipped
	for i := 1; i < len(q.drafts); i++ {
		next := (q.index + i) % len(q.drafts)
		if !q.drafts[next].answered && !q.drafts[next].skipped {
			q.index = next
			q.notesMode = false
			return true
		}
	}
	return false
}

func (q *questionForm) key(input tui.Key) bool {
	draft := &q.drafts[q.index]
	selected := draft.selected
	q.validation = ""
	options := questionOptions(q.request.Items[q.index])
	switch input.Code {
	case "escape", "tab", "backtab":
		if q.editingNotes() {
			draft.notes = editor{}
			q.notesMode = false
		} else if input.Code != "escape" {
			q.notesMode = !q.notesMode
		}
	case "up":
		if !q.notesMode {
			draft.selected = max(0, draft.selected-1)
		} else {
			draft.notes.vertical(-1, max(1, q.noteWidth))
		}
	case "down":
		if !q.notesMode {
			draft.selected = min(max(0, len(options)-1), draft.selected+1)
		} else {
			draft.notes.vertical(1, max(1, q.noteWidth))
		}
	case "left", "right":
		if q.notesMode {
			draft.notes.key(input)
			break
		}
		if input.Code == "left" {
			q.index = max(0, q.index-1)
		} else {
			q.index = min(len(q.drafts)-1, q.index+1)
		}
	case "enter", "ctrl-s":
		if input.Code == "enter" && len(options) == 0 && strings.TrimSpace(draft.notes.text) == "" {
			q.validation = "Type an answer before submitting."
			return false
		}
		if q.advance(input.Code == "ctrl-s") {
			return false
		}
		answers := make(map[string]string, len(q.drafts))
		for i, item := range q.request.Items {
			d := q.drafts[i]
			if d.skipped {
				continue
			}
			value := strings.TrimSpace(d.notes.text)
			if choices := questionOptions(item); len(choices) > 0 {
				label := choices[d.selected].Label
				if value == "" {
					value = label
				} else if !strings.EqualFold(label, noneOfTheAbove) && d.explicit {
					value = label + "\n" + value
				}
			}
			answers[item.ID] = value
		}
		q.answers = answers
		return true
	default:
		if !q.notesMode && input.Code == "text" {
			if n, err := strconv.Atoi(input.Text); err == nil && n >= 1 && n <= len(options) {
				draft.explicit = true
				draft.selected = n - 1
				if !strings.EqualFold(options[draft.selected].Label, noneOfTheAbove) {
					q.advance(false)
				}
				break
			}
		}
		if input.Code == "text" || input.Code == "paste" {
			q.notesMode = true
		}
		if q.notesMode || len(options) == 0 {
			draft.notes.key(input)
		}
	}
	if draft.selected != selected {
		draft.explicit = true
		draft.keepNotesOpen = false
	}
	if q.notesMode && len(options) > 0 && strings.EqualFold(options[draft.selected].Label, noneOfTheAbove) {
		draft.keepNotesOpen = true
	}
	return false
}

func (a *app) syncQuestions(reopen, display bool) {
	if a.conv == nil || a.conv.Store == nil {
		return
	}
	if a.questionForms == nil {
		a.questionForms = map[string]*questionForm{}
	}
	queued := map[string]bool{}
	if a.conv.Session != nil {
		for _, item := range a.conv.Session.InputQueue().Pending {
			if meta := item.Message.Metadata; meta != nil {
				queued[meta.QuestionID] = true
			}
		}
	}
	for _, pending := range a.conv.Store.PendingQuestions() {
		if queued[pending.ID] {
			continue
		}
		if pending.Sync && a.run != nil {
			continue
		}
		form := a.questionForms[pending.ID]
		if form == nil {
			form = newQuestionForm(coding.FormQuestions(pending.Batch))
			form.helpText = a.questionHints
			form.pending = pending
			a.questionForms[pending.ID] = form
			if display {
				a.view.message("assistant", pending.Display())
			}
		}
		if a.question == nil && a.retryAnswer == nil && (reopen || !form.hidden) {
			form.hidden = false
			a.question = form
			a.picker = nil
		}
	}
}

func (a *app) submitQuestions(form *questionForm) {
	pending := form.pending
	replies := pending.Replies(form.answers)
	var err error
	if len(replies) == 0 {
		err = a.conv.Store.SkipQuestions(pending.ID)
	} else {
		msg := pending.Answer(form.answers)
		if a.run != nil {
			if pending.Sync {
				a.retryAnswer = form
				return
			}
			err = a.run.Steer(msg)
			if errors.Is(err, errs.ErrConflict) {
				a.retryAnswer = form
				return
			}
		} else {
			tracked := pending.PlanID != ""
			a.startTurn(nil, replies.Display(), a.mode == prompt.Plan && !tracked, tracked, func(ctx context.Context) (*core.Run, error) {
				return a.conv.StartAnswer(ctx, a.mode, pending, msg)
			})
			if a.run == nil {
				a.question = form
				return
			}
		}
	}
	if err != nil {
		form.validation = err.Error()
		a.question = form
		return
	}
	for i, d := range form.drafts {
		if d.skipped {
			a.view.message("notice", "Skipped · "+pending.Questions[i].Text)
		}
	}
	delete(a.questionForms, pending.ID)
	a.syncQuestions(false, false)
}
