package terminal

import (
	"fmt"
	"os"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

type painter struct {
	tui.Screen
	outputsExpanded bool
	pager           *transcriptPager
	visibleHistory  []string
	home            string
	liveTools       map[string]liveToolRows
	interruptHint   string
	writeErr        error
	stepIDs         map[string]string
	folds           map[string]bool
	markdown        *bool
	previewLines    *int
	animate         *bool
	skillNames      []string
	history         []session.Cell
	header          *banner
	sourceBytes     int
	archive         *session.Store
	archivedTurns   int
	resumedTurns    int
	droppedCells    int
}

type banner struct{ version, model, directory string }

func (p *painter) clearScreen() {
	p.Clear()
	p.visibleHistory = nil
	p.liveTools = nil
}

func (p *painter) rebuild() {
	p.clearScreen()
	if p.header != nil {
		p.paintWelcome(p.header.version, p.header.model, p.header.directory)
	}
	p.paintHistory()
}

func (p *painter) resetHistory() {
	p.outputsExpanded = false
	p.stepIDs = nil
	p.folds = nil
	p.skillNames = nil
	p.history = nil
	p.header = nil
	p.sourceBytes = 0
	p.archivedTurns = 0
	p.resumedTurns = 0
	p.archive = nil
	p.droppedCells = 0
	p.clearScreen()
}

func (p *painter) remember(kind, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	p.history = append(p.history, session.Cell{Kind: kind, Text: text})
	p.sourceBytes += len(text)
}

// Only committed rows still above the live frame can be covered by the pager.
func (p *painter) keepVisibleHistory(available int) {
	if n := len(p.visibleHistory) - max(0, available); n > 0 {
		clear(p.visibleHistory[:n])
		p.visibleHistory = p.visibleHistory[n:]
	}
}

func (p *painter) commit(lines ...string) {
	p.Erase()
	available := max(0, p.Height-1)
	p.keepVisibleHistory(available - len(lines))
	p.visibleHistory = append(p.visibleHistory, lines[max(0, len(lines)-available):]...)
	for _, line := range lines {
		p.Buffer.WriteString(line)
		p.Buffer.WriteString("\r\n")
		// Stream long replays in batches. The size is a flush threshold, not a row or output limit.
		if p.Buffer.Len() >= 64<<10 && p.Output != nil {
			// Defer large background writes until the frozen page closes.
			if p.pager != nil {
				p.pager.replay = true
				p.Buffer.Reset()
				return
			}
			if p.writeErr != nil {
				return
			}
			_, p.writeErr = p.Buffer.WriteTo(p.Output)
		}
	}
}

func (p *painter) frame(view tui.Layout) error {
	if p.writeErr != nil {
		return p.writeErr
	}
	view = p.Fit(view)
	p.keepVisibleHistory(p.Height - len(view.Rows))
	return p.Paint(view)
}

func (p *painter) welcome(version, model, directory string) {
	p.header = &banner{version, model, directory}
	p.paintWelcome(version, model, directory)
}

func (p *painter) paintWelcome(version, model, directory string) {
	if home, _ := os.UserHomeDir(); home != "" {
		if rel, ok := strings.CutPrefix(directory, home+"/"); ok {
			directory = "~/" + rel
		} else if directory == home {
			directory = "~"
		}
	}
	if p.Width < 30 {
		p.commit(tui.Truncate("Clara Code "+version, p.Width), "")
		return
	}
	directory = tui.SingleLine(directory)
	const labelWidth = 13
	const modelHint = "   /model to change"
	width := min(p.Width, max(48, 4+labelWidth+tui.Width(directory), 4+labelWidth+len(modelHint)+tui.Width(model)))
	title := p.Style(tui.Dim, ">_< ") + p.Style(tui.Bold, "Clara Code ") + p.Style(tui.Dim, "("+version+")")
	var lines []string
	lines = append(lines, p.Style(tui.Dim, "╭"+strings.Repeat("─", width-2)+"╮"))
	inside := func(value string, cells int) {
		lines = append(lines, p.Style(tui.Dim, "│")+" "+value+strings.Repeat(" ", max(0, width-4-cells))+" "+p.Style(tui.Dim, "│"))
	}
	inside(title, tui.Width(">_< Clara Code ("+version+")"))
	inside("", 0)
	label := func(name, value string) {
		label := fmt.Sprintf("%-*s", labelWidth, name)
		value = tui.Truncate(value, width-4-len(label))
		inside(p.Style(tui.Dim, label)+value, len(label)+tui.Width(value))
	}
	value := tui.Clean(model)
	label("model:", value)
	// The wide layout has room for the same model-switch hint as the reference.
	if tui.Width(value)+labelWidth+len(modelHint) <= width-4 {
		lines = lines[:len(lines)-1]
		inside(p.Style(tui.Dim, fmt.Sprintf("%-*s", labelWidth, "model:"))+value+"   "+p.Style(tui.Accent, "/model")+p.Style(tui.Dim, " to change"),
			labelWidth+tui.Width(value)+len(modelHint))
	}
	label("directory:", tui.Clean(directory))
	lines = append(lines, p.Style(tui.Dim, "╰"+strings.Repeat("─", width-2)+"╯"), "")
	p.commit(lines...)
}

func (p *painter) message(kind, text string) {
	text = strings.TrimRight(tui.Clean(text), "\n")
	if text == "" {
		return
	}
	p.remember(kind, text)
	p.paintMessage(kind, text)
}

func (p *painter) messageRows(kind, text string, images ...session.Attachment) []string {
	text = strings.TrimRight(tui.Clean(text), "\n")
	if text == "" {
		return nil
	}
	// Live and saved cancellations share this transcript notice.
	interrupted := kind == "notice" && text == "Interrupted"
	if interrupted {
		kind = "error"
		text = "Conversation interrupted - tell the model what to do differently."
	}
	width := max(1, p.Width-2)
	var body []string
	switch kind {
	case session.ProposedPlanKind:
		return p.proposedPlanRows(text)
	case session.ContextCompactedKind, session.GoalUpdatedKind:
		return p.transcriptNoteRows("· ", text)
	case planCompletedKind:
		return []string{p.Style(tui.Accent, tui.Truncate("● "+text, p.Width)), ""}
	case threadForkedKind:
		return p.dividerRows("Forked from " + text)
	case modelChangedKind:
		return p.dividerRows(text)
	case "user":
		body = p.HighlightRows(tui.Wrap(text, width), p.promptSpans(text, len(images)), width)
	case "assistant":
		if p.markdown != nil && !*p.markdown {
			for _, row := range tui.Wrap(text, width) {
				body = append(body, row.Text)
			}
		} else {
			body = p.Markdown(text, width)
		}
	default:
		for _, row := range tui.Wrap(text, width) {
			body = append(body, tui.Truncate(row.Text, width))
		}
	}
	marker, style := markerFor(kind)
	if !interrupted {
		marker = p.Style(style, marker)
	}
	for i := range body {
		prefix := "  "
		if i == 0 {
			prefix = marker + " "
		}
		if p.Width < 4 {
			prefix = ""
		}
		body[i] = prefix + body[i]
		if interrupted {
			body[i] = p.Style(style, body[i])
		}
	}
	return append(body, "")
}

func (p *painter) paintMessage(kind, text string) {
	p.commit(p.messageRows(kind, text)...)
}

func markerFor(kind string) (string, string) {
	switch kind {
	case "user":
		return "❯", tui.Bold
	case "assistant":
		return "●", tui.Dim
	case "activity":
		return "↳", tui.Dim
	case "error":
		return "■", tui.Red
	case "warning":
		return "·", "\x1b[33m"
	default:
		return "·", tui.Accent
	}
}

type editor struct {
	images []imageSpan
	skills []tui.Range
	text   string
	at     int
	motion tui.VerticalMotion
}

func (e *editor) replace(text string) {
	e.text, e.at = "", 0
	e.images = nil
	e.skills = nil
	e.insert(text)
}

func (e *editor) insert(text string) {
	e.motion.Reset()
	text = tui.Clean(text)
	for i := range e.images {
		if e.images[i].start >= e.at {
			e.images[i].start += len(text)
			e.images[i].end += len(text)
		}
	}
	e.shiftSkills(e.at, len(text))
	e.text = e.text[:e.at] + text + e.text[e.at:]
	e.at += len(text)
	e.at = e.boundary(e.at, 1)
}

func (e *editor) boundary(at, direction int) int {
	for _, span := range e.inlineSpans() {
		if span.Start < at && at < span.End {
			if direction < 0 {
				return span.Start
			}
			return span.End
		}
	}
	return tui.GraphemeBoundary(e.text, at, direction)
}

func (e *editor) next(direction int) int {
	return e.boundary(tui.MoveGrapheme(e.text, e.at, direction), direction)
}

func (e *editor) delete(start, end int) {
	e.motion.Reset()
	for _, span := range e.inlineSpans() {
		if start < span.End && end > span.Start {
			start, end = min(start, span.Start), max(end, span.End)
		}
	}
	images := e.images[:0]
	for _, span := range e.images {
		if start < span.end && end > span.start {
			continue
		}
		if span.start >= end {
			span.start -= end - start
			span.end -= end - start
		}
		images = append(images, span)
	}
	e.images = images
	skills := e.skills[:0]
	for _, span := range e.skills {
		if start < span.End && end > span.Start {
			continue
		}
		if span.Start >= end {
			span.Start -= end - start
			span.End -= end - start
		}
		skills = append(skills, span)
	}
	e.skills = skills
	e.text = e.text[:start] + e.text[end:]
	e.at = e.boundary(start, -1)
}

func (e *editor) word(direction int) int {
	return e.boundary(tui.MoveWord(e.text, e.at, direction), direction)
}

func (e *editor) key(input tui.Key) bool {
	e.motion.Reset()
	switch input.Code {
	case "text", "paste":
		e.insert(input.Text)
	case "newline":
		e.insert("\n")
	case "left":
		e.at = e.next(-1)
	case "right":
		e.at = e.next(1)
	case "word-left":
		e.at = e.word(-1)
	case "word-right":
		e.at = e.word(1)
	case "home", "ctrl-a":
		e.at = e.boundary(strings.LastIndex(e.text[:e.at], "\n")+1, -1)
	case "end", "ctrl-e":
		offset := strings.Index(e.text[e.at:], "\n")
		if offset < 0 {
			e.at = len(e.text)
		} else {
			e.at += offset
		}
		e.at = e.boundary(e.at, 1)
	case "backspace":
		if e.at > 0 {
			e.delete(e.next(-1), e.at)
		}
	case "delete", "ctrl-d":
		e.delete(e.at, e.next(1))
	case "ctrl-w":
		e.delete(e.word(-1), e.at)
	case "ctrl-u":
		e.delete(strings.LastIndex(e.text[:e.at], "\n")+1, e.at)
	case "ctrl-k":
		end := strings.Index(e.text[e.at:], "\n")
		if end < 0 {
			end = len(e.text) - e.at
		}
		e.delete(e.at, e.at+end)
	default:
		return false
	}
	return true
}

func (e *editor) vertical(direction, width int) {
	at := e.motion.Move(e.text, e.at, direction, width)
	e.at = e.boundary(at, direction)
}

func (p *painter) cellRows(cell session.Cell) []string {
	if p.hiddenThought(cell) {
		return nil
	}
	if cell.Checklist != nil {
		return append(p.checklistRows(cell.Checklist, time.Time{}), "")
	}
	if cell.Kind == "attachments" {
		return p.attachmentHistory(cell.Attachments)
	}
	if cell.Tool != nil {
		return p.stepDetail(*cell.Tool, time.Now())
	}
	if cell.Kind == session.ThoughtKind {
		return p.thoughtRows(cell)
	}
	return p.messageRows(cell.Kind, transcriptCellText(cell), cell.Attachments...)
}

func (p *painter) cell(cell session.Cell) bool {
	if p.rememberCell(cell) {
		return true
	}
	if rows := p.cellRows(cell); len(rows) > 0 {
		p.commit(rows...)
	}
	return false
}

func (p *painter) rememberCell(cell session.Cell) bool {
	if cell.Kind == session.ThoughtKind {
		p.rememberStep(stepKey(cell), nil)
	}
	if len(cell.Attachments) > 0 || cell.Checklist != nil || cell.Kind == session.ThoughtKind {
		p.history = append(p.history, cell)
		p.sourceBytes += cell.DisplayBytes()
		return false
	}
	if cell.Tool == nil {
		p.remember(cell.Kind, strings.TrimRight(tui.Clean(transcriptCellText(cell)), "\n"))
		return false
	}
	activity := *cell.Tool
	p.rememberStep(activity.Key(), nil)
	for i, old := range p.history {
		if old.Tool != nil && old.Tool.Key() == activity.Key() {
			p.sourceBytes += activity.DisplayBytes() - old.Tool.DisplayBytes()
			p.history[i].Tool = &activity
			return true
		}
	}
	p.history = append(p.history, session.Cell{Kind: "tool", Tool: &activity})
	p.sourceBytes += activity.DisplayBytes()
	return false
}
