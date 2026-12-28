package terminal

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	session "clara/internal/store/code"
	"github.com/rivo/uniseg"
)

type painter struct {
	expandSteps  bool
	liveSteps    map[string]bool
	stepIDs      map[string]string
	folds        map[string]bool
	output       io.Writer
	buf          bytes.Buffer
	width        int
	height       int
	rows         int
	cursorRow    int
	cursorHidden bool
	lastFrame    paintedFrame
	color        bool
	markdown     *bool
	previewLines *int
	animate      *bool
	history      []session.Cell
	header       *banner
	sourceBytes  int
	dropped      bool
	droppedCells int
}

type paintedFrame struct {
	rows          []string
	cursor        cursorPosition
	width, height int
}

type banner struct{ version, model, directory string }

func (p *painter) clearScreen() {
	p.buf.Reset()
	p.buf.WriteString("\x1b[0m\x1b[r\x1b[H\x1b[2J\x1b[3J")
	p.rows = 0
	p.cursorRow = 0
	p.lastFrame = paintedFrame{}
}

func (p *painter) rebuild() {
	p.clearScreen()
	if p.header != nil {
		p.paintWelcome(p.header.version, p.header.model, p.header.directory)
	}
	p.paintHistory()
}

const maxHistoryRows = 1000

func (p *painter) paintHistory() {
	var rows [maxHistoryRows]string
	start := len(rows)
	truncated := p.dropped
	for i := len(p.history) - 1; i >= 0; i-- {
		var rendered []string
		if key := stepKey(p.history[i]); key != "" && p.folded(key) {
			end := i + 1
			for i > 0 && p.section(stepKey(p.history[i-1])) == p.section(key) {
				i--
			}
			rendered = p.sectionSummary(p.history[i:end])
		} else {
			rendered = p.cellRows(p.history[i])
		}
		keep := min(start, len(rendered))
		start -= keep
		copy(rows[start:], rendered[len(rendered)-keep:])
		if keep < len(rendered) || (start == 0 && i > 0) {
			truncated = true
			break
		}
	}
	if truncated {
		notice := p.messageRows("notice", "Earlier display history omitted. Saved conversations remain available.")
		p.commit(notice...)
		start = max(start, len(notice))
	}
	if start < len(rows) {
		p.commit(rows[start:]...)
	}
}

func (p *painter) resetHistory() {
	p.liveSteps = nil
	p.stepIDs = nil
	p.folds = nil
	p.history = nil
	p.header = nil
	p.sourceBytes = 0
	p.dropped = false
	p.droppedCells = 0
	p.clearScreen()
}

func (p *painter) remember(kind, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	p.history = append(p.history, session.Cell{Kind: kind, Text: text})
	p.sourceBytes += len(text)
	p.trimHistory()
}

func (p *painter) trimHistory() {
	for p.sourceBytes > 32<<20 && len(p.history) > 1 {
		p.sourceBytes -= p.history[0].DisplayBytes()
		p.history[0] = session.Cell{}
		p.history = p.history[1:]
		p.droppedCells++
		p.dropped = true
	}
}

const (
	reset        = "\x1b[0m"
	dim          = "\x1b[2m"
	bold         = "\x1b[1m"
	accent       = "\x1b[36m"
	purple       = "\x1b[95m"
	red          = "\x1b[31m"
	reverseVideo = "\x1b[7m"
)

func (p *painter) style(code, text string) string {
	if !p.color || code == "" || text == "" {
		return text
	}
	return code + text + reset
}

func (p *painter) erase() {
	p.lastFrame = paintedFrame{}
	if p.rows == 0 {
		return
	}
	p.buf.WriteByte('\r')
	if p.cursorRow > 0 {
		fmt.Fprintf(&p.buf, "\x1b[%dA", min(p.cursorRow, max(p.height-1, 0)))
	}
	// Erasing from the top-left sends the whole live frame to tmux scrollback.
	p.buf.WriteString("\x1b[K")
	if p.rows > 1 && p.height > 1 {
		p.buf.WriteString("\x1b[B\x1b[J\x1b[A")
	}
	p.rows = 0
	p.cursorRow = 0
}

func (p *painter) commit(lines ...string) {
	p.erase()
	for _, line := range lines {
		p.buf.WriteString(line)
		p.buf.WriteString("\r\n")
	}
}

func (p *painter) setCursorVisible(visible bool) {
	if visible == !p.cursorHidden {
		return
	}
	if visible {
		p.buf.WriteString("\x1b[?25h")
	} else {
		p.buf.WriteString("\x1b[?25l")
	}
	p.cursorHidden = !visible
}

func (p *painter) contentHeight() int {
	return max(1, p.height-1)
}

func (p *painter) frame(view layout) error {
	view = view.slice(0, p.contentHeight())
	if p.height > 1 {
		minRows := 0
		if view.cursor != nil {
			minRows = view.cursor.row + 1
		}
		for len(view.rows) > minRows && view.rows[len(view.rows)-1] == "" {
			view.rows = view.rows[:len(view.rows)-1]
		}
		view.rows = append(view.rows, "")
	}
	visible := view.cursor != nil && view.cursor.column >= 0 && view.cursor.column < p.width
	cursor := cursorPosition{column: -1}
	if visible {
		cursor = *view.cursor
	}
	last := p.lastFrame
	if p.buf.Len() == 0 && p.width == last.width && p.height == last.height && cursor == last.cursor && slices.Equal(view.rows, last.rows) {
		return nil
	}
	p.erase()
	for index, line := range view.rows {
		if index > 0 {
			p.buf.WriteString("\r\n")
		}
		p.buf.WriteString(line)
		p.buf.WriteString("\x1b[K")
	}
	p.rows = len(view.rows)
	p.cursorRow = max(0, p.rows-1)
	if visible {
		p.buf.WriteByte('\r')
		if up := p.cursorRow - cursor.row; up > 0 {
			fmt.Fprintf(&p.buf, "\x1b[%dA", up)
		}
		fmt.Fprintf(&p.buf, "\x1b[%dG", cursor.column+1)
		p.cursorRow = cursor.row
	}
	p.setCursorVisible(visible)
	if _, err := p.buf.WriteTo(p.output); err != nil {
		return err
	}
	p.lastFrame = paintedFrame{rows: slices.Clone(view.rows), cursor: cursor, width: p.width, height: p.height}
	return nil
}

func (p *painter) finish(restoreKeys string) error {
	p.erase()
	p.buf.WriteString(restoreKeys)
	p.buf.WriteString("\x1b[0m\x1b[?2004l\x1b[?25h")
	p.cursorHidden = false
	_, err := p.buf.WriteTo(p.output)
	return err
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
	if p.width < 30 {
		p.commit(truncate("Clara Code "+version, p.width), "")
		return
	}
	directory = singleLine(directory)
	const labelWidth = 13
	const modelHint = "   /model to change"
	width := min(p.width, max(48, 4+labelWidth+widthOf(directory), 4+labelWidth+len(modelHint)+widthOf(model)))
	title := p.style(dim, ">_< ") + p.style(bold, "Clara Code ") + p.style(dim, "("+version+")")
	var lines []string
	lines = append(lines, p.style(dim, "╭"+strings.Repeat("─", width-2)+"╮"))
	inside := func(value string, cells int) {
		lines = append(lines, p.style(dim, "│")+" "+value+strings.Repeat(" ", max(0, width-4-cells))+" "+p.style(dim, "│"))
	}
	inside(title, widthOf(">_< Clara Code ("+version+")"))
	inside("", 0)
	label := func(name, value string) {
		label := fmt.Sprintf("%-*s", labelWidth, name)
		value = truncate(value, width-4-len(label))
		inside(p.style(dim, label)+value, len(label)+widthOf(value))
	}
	value := clean(model)
	label("model:", value)
	// The wide layout has room for the same model-switch hint as the reference.
	if widthOf(value)+labelWidth+len(modelHint) <= width-4 {
		lines = lines[:len(lines)-1]
		inside(p.style(dim, fmt.Sprintf("%-*s", labelWidth, "model:"))+value+"   "+p.style(accent, "/model")+p.style(dim, " to change"),
			labelWidth+widthOf(value)+len(modelHint))
	}
	label("directory:", clean(directory))
	lines = append(lines, p.style(dim, "╰"+strings.Repeat("─", width-2)+"╯"), "")
	p.commit(lines...)
}

func (p *painter) message(kind, text string) {
	text = strings.TrimRight(clean(text), "\n")
	if text == "" {
		return
	}
	p.remember(kind, text)
	p.paintMessage(kind, text)
}

func (p *painter) messageRows(kind, text string) []string {
	text = strings.TrimRight(clean(text), "\n")
	if text == "" {
		return nil
	}
	// Live and saved cancellations share this transcript notice.
	interrupted := kind == "notice" && text == "Interrupted"
	if interrupted {
		kind = "error"
		text = "Conversation interrupted - tell the model what to do differently."
	}
	width := max(1, p.width-2)
	var body []string
	switch kind {
	case session.ProposedPlanKind:
		return p.proposedPlanRows(text)
	case session.ContextCompactedKind, session.GoalUpdatedKind:
		return p.transcriptNoteRows("· ", text)
	case turnCompletedKind:
		return p.transcriptNoteRows("  ", text)
	case planCompletedKind:
		return []string{p.style(accent, truncate("  "+text, p.width)), ""}
	case threadForkedKind:
		return p.dividerRows("Forked from " + text)
	case modelChangedKind:
		return p.dividerRows(text)
	case "assistant":
		if p.markdown != nil && !*p.markdown {
			for _, row := range wrap(text, width) {
				body = append(body, row.text)
			}
		} else {
			body = p.markdownRows(text, width)
		}
	case "diff":
		for _, row := range wrap(text, width) {
			style := ""
			if strings.HasPrefix(row.text, "+") {
				style = "\x1b[32m"
			}
			if strings.HasPrefix(row.text, "-") {
				style = red
			}
			body = append(body, p.style(style, truncate(row.text, width)))
		}
	default:
		for _, row := range wrap(text, width) {
			body = append(body, truncate(row.text, width))
		}
	}
	marker, style := markerFor(kind)
	if !interrupted {
		marker = p.style(style, marker)
	}
	for i := range body {
		prefix := "  "
		if i == 0 {
			prefix = marker + " "
		}
		if p.width < 4 {
			prefix = ""
		}
		body[i] = prefix + body[i]
		if interrupted {
			body[i] = p.style(style, body[i])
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
		return "❯", bold
	case "assistant":
		return "●", dim
	case "activity":
		return "↳", dim
	case "error":
		return "■", red
	case "warning":
		return "·", "\x1b[33m"
	default:
		return "·", accent
	}
}

func clean(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, text)
}

func singleLine(text string) string {
	return strings.Join(strings.Fields(clean(text)), " ")
}

func widthOf(text string) int { return uniseg.StringWidth(text) }

func truncate(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if widthOf(text) <= width {
		return text
	}
	if width == 1 {
		return "…"
	}
	it := uniseg.NewGraphemes(text)
	var result strings.Builder
	for it.Next() && it.Width() <= width-1 {
		result.WriteString(it.Str())
		width -= it.Width()
	}
	return result.String() + "…"
}

type row struct {
	text       string
	start, end int
}

func wrap(text string, width int) []row {
	width = max(1, width)
	var rows []row
	iterator := uniseg.NewGraphemes(text)
	start, cells := 0, 0
	for iterator.Next() {
		from, to := iterator.Positions()
		if iterator.Str() == "\n" {
			rows = append(rows, row{text[start:from], start, from})
			start, cells = to, 0
			continue
		}
		if cells > 0 && cells+iterator.Width() > width {
			rows = append(rows, row{text[start:from], start, from})
			start, cells = from, 0
		}
		cells += iterator.Width()
	}
	return append(rows, row{text[start:], start, len(text)})
}

type editor struct {
	images         []imageSpan
	skills         []inlineSpan
	text           string
	at             int
	verticalColumn int
	verticalSet    bool
}

func (e *editor) replace(text string) {
	e.text, e.at = "", 0
	e.images = nil
	e.skills = nil
	e.insert(text)
}

func (e *editor) insert(text string) {
	e.verticalSet = false
	text = clean(text)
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
		if span.start < at && at < span.end {
			if direction < 0 {
				return span.start
			}
			return span.end
		}
	}
	it := uniseg.NewGraphemes(e.text)
	for it.Next() {
		start, end := it.Positions()
		if start < at && at < end {
			if direction < 0 {
				return start
			}
			return end
		}
	}
	return at
}

func (e *editor) next(direction int) int {
	iterator := uniseg.NewGraphemes(e.text)
	for iterator.Next() {
		start, end := iterator.Positions()
		if direction < 0 && end >= e.at {
			return e.boundary(start, -1)
		}
		if direction > 0 && end > e.at {
			return e.boundary(end, 1)
		}
	}
	return e.at
}

func (e *editor) delete(start, end int) {
	e.verticalSet = false
	for _, span := range e.inlineSpans() {
		if start < span.end && end > span.start {
			start, end = min(start, span.start), max(end, span.end)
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
		if start < span.end && end > span.start {
			continue
		}
		if span.start >= end {
			span.start -= end - start
			span.end -= end - start
		}
		skills = append(skills, span)
	}
	e.skills = skills
	e.text = e.text[:start] + e.text[end:]
	e.at = e.boundary(start, -1)
}

func (e *editor) word(direction int) int {
	at := e.at
	space := func(r rune) bool { return unicode.IsSpace(r) }
	if direction < 0 {
		for at > 0 {
			r, size := utf8.DecodeLastRuneInString(e.text[:at])
			if !space(r) {
				break
			}
			at -= size
		}
		for at > 0 {
			r, size := utf8.DecodeLastRuneInString(e.text[:at])
			if space(r) {
				break
			}
			at -= size
		}
	} else {
		for at < len(e.text) {
			r, size := utf8.DecodeRuneInString(e.text[at:])
			if space(r) {
				break
			}
			at += size
		}
		for at < len(e.text) {
			r, size := utf8.DecodeRuneInString(e.text[at:])
			if !space(r) {
				break
			}
			at += size
		}
	}
	return e.boundary(at, direction)
}

func (e *editor) key(input key) bool {
	e.verticalSet = false
	switch input.code {
	case "text", "paste":
		e.insert(input.text)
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
	rows := wrap(e.text, max(1, width))
	if last := rows[len(rows)-1]; e.at == last.end && widthOf(last.text) >= width {
		rows = append(rows, row{start: e.at, end: e.at})
	}
	current := 0
	for i, line := range rows {
		if line.start <= e.at {
			current = i
		}
	}
	if !e.verticalSet {
		e.verticalColumn = widthOf(e.text[rows[current].start:e.at])
		e.verticalSet = true
	}
	target := min(max(0, current+direction), len(rows)-1)
	line := rows[target]
	e.at = line.start
	column := 0
	it := uniseg.NewGraphemes(line.text)
	for it.Next() {
		if column+it.Width() > e.verticalColumn {
			break
		}
		_, end := it.Positions()
		e.at = line.start + end
		column += it.Width()
	}
	e.at = e.boundary(e.at, direction)
}

func (p *painter) cellRows(cell session.Cell) []string {
	if cell.Checklist != nil {
		switch cell.Kind {
		case checklistLiveKind:
			return nil
		case checklistSummaryKind:
			return []string{p.style(dim, truncate("  ▸ "+checklistLabel(cell.Checklist), p.width))}
		}
		rows, _ := p.checklistRows(cell.Checklist, time.Time{})
		return append(rows, "")
	}
	if len(cell.Attachments) > 0 {
		return p.attachmentHistory(cell.Attachments)
	}
	if cell.Tool != nil {
		return p.stepDetail(*cell.Tool, time.Now())
	}
	if cell.Kind == session.ThoughtKind {
		return p.messageRows("activity", "Thought · "+cell.Text)
	}
	return p.messageRows(cell.Kind, transcriptCellText(cell))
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
		p.trimHistory()
		return false
	}
	if cell.Tool == nil {
		p.remember(cell.Kind, strings.TrimRight(clean(transcriptCellText(cell)), "\n"))
		return false
	}
	activity := *cell.Tool
	p.rememberStep(activity.Key(), nil)
	for i, old := range p.history {
		if old.Tool != nil && old.Tool.Key() == activity.Key() {
			p.sourceBytes += activity.DisplayBytes() - old.Tool.DisplayBytes()
			p.history[i].Tool = &activity
			p.trimHistory()
			return true
		}
	}
	p.history = append(p.history, session.Cell{Kind: "tool", Tool: &activity})
	p.sourceBytes += activity.DisplayBytes()
	p.trimHistory()
	return false
}
