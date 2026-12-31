package terminal

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
	"github.com/charmbracelet/x/ansi"
)

func toolTime(t session.ToolActivity, now time.Time) string {
	d := time.Duration(t.DurationMS) * time.Millisecond
	switch {
	case t.Active() && !t.Started.IsZero():
		d = now.Sub(t.Started)
	case d == 0 && !t.Finished.IsZero() && !t.Started.IsZero():
		d = t.Finished.Sub(t.Started)
	}
	return stepDuration(d)
}

func toolColor(t session.ToolActivity) string {
	switch t.Status {
	case "succeeded":
		return "\x1b[32m"
	case "failed":
		return tui.Red
	case "running":
		return tui.Accent
	case "background":
		return tui.Purple
	default:
		return tui.Dim
	}
}

func toolStatus(t session.ToolActivity, now time.Time, script bool) []tui.Span {
	var spans []tui.Span
	switch t.Status {
	case "failed":
		hasExit := t.ExitCode != nil && *t.ExitCode != 0
		if script || !hasExit {
			spans = append(spans, tui.Span{Text: "failed", Style: tui.Red})
		}
		if hasExit {
			spans = append(spans, tui.Span{Text: fmt.Sprintf("exit %d", *t.ExitCode), Style: tui.Red})
		}
	case "background", "cancelled":
		if !script {
			spans = append(spans, tui.Span{Text: t.Status, Style: tui.Dim})
		}
	}
	if duration := toolTime(t, now); duration != "" {
		spans = append(spans, tui.Span{Text: duration, Style: tui.Dim})
	}
	return spans
}

type liveToolRows struct {
	source       session.ToolActivity
	width        int
	expanded     bool
	incomplete   bool
	arguments    string
	code, output []string
}

// Reuse the expensive part of a live frame between spinner ticks. Completed
// scrollback is rendered once and must not accumulate in this cache.
func (p *painter) toolBody(t session.ToolActivity, width int, live bool) liveToolRows {
	key := t.Key()
	cache := live && key != ""
	if cache {
		previous := p.liveTools[key]
		if previous.source == t && previous.width == width && previous.expanded == p.outputsExpanded {
			return previous
		}
	}
	body := liveToolRows{source: t, width: width, expanded: p.outputsExpanded}
	t = session.DisplayToolActivity(p.home, t, p.outputsExpanded)
	body.arguments = t.Arguments
	if t.Name == "codemode" {
		code := strings.TrimSuffix(tui.Clean(t.Code()), "\n")
		body.code = p.scriptSourceRows(code, callWidth(width))
		body.incomplete = t.OutputIncomplete
	}
	if t.Name != "codemode" || p.outputsExpanded {
		body.output = p.toolOutputRows(t, width)
	}
	if cache {
		if p.liveTools == nil {
			p.liveTools = make(map[string]liveToolRows)
		}
		p.liveTools[key] = body
	}
	return body
}

func (p *painter) scriptRows(parent session.ToolActivity, children []session.ToolActivity, now time.Time) []string {
	width := p.Width - len(p.toolIndent(parent))
	script := p.toolBody(parent, width, parent.Active())
	if !p.outputsExpanded && !script.incomplete && checklistOnlyScript(parent, children) {
		return nil
	}
	count := max(parent.CallCount, len(children))
	status := []tui.Span{{Text: stepCount(count, "call"), Style: tui.Dim}}
	status = append(status, toolStatus(parent, now, true)...)
	p.addInterruptHint(status, callWidth(width))
	rows := p.appendCallStatus(slices.Clone(script.code), status, callWidth(width))
	if !p.outputsExpanded && len(rows) > 3 {
		label := status[0]
		if parent.Status == "failed" {
			label = tui.Span{Text: "failed", Style: tui.Red}
		}
		rows = append(slices.Clone(script.code), p.Style(label.Style, tui.Truncate(label.Text, callWidth(width))))
	}
	p.markCall(rows, parent, width, now)
	if !p.outputsExpanded {
		parent.OutputIncomplete = script.incomplete
		if result, style := p.scriptResultPreview(parent, children); result != "" {
			prefix := outputPrefix(width)
			rows = append(rows, p.Style(style, prefix+tui.Truncate(result, width-tui.Width(prefix))))
		}
		return append(rows, "")
	}
	indent := strings.Repeat(" ", tui.Width(outputPrefix(width)))
	inner := width - len(indent)
	for _, child := range children {
		call := p.toolBody(child, inner, parent.Active())
		child.Arguments = call.arguments
		for _, line := range p.callRows(child, now, inner, true) {
			rows = append(rows, indent+line)
		}
		for _, line := range call.output {
			rows = append(rows, indent+line)
		}
	}
	rows = append(rows, script.output...)
	return append(rows, "")
}

func (p *painter) toolRows(activity session.ToolActivity, now time.Time) []string {
	if activity.Name == "codemode" {
		return p.scriptRows(activity, nil, now)
	}
	width := p.Width - len(p.toolIndent(activity))
	body := p.toolBody(activity, width, activity.Active())
	activity.Arguments = body.arguments
	rows := p.callRows(activity, now, width, false)
	rows = append(rows, body.output...)
	return append(rows, "")
}

func (p *painter) callRows(t session.ToolActivity, now time.Time, width int, nested bool) []string {
	title, detail := toolTitle(t), toolDetail(t)
	style, open, close := tui.Bold, "(", ")"
	_, showEmpty := toolPresentations[t.Name]
	if t.Interaction != "" {
		title, detail, style = t.Title, t.Detail, tui.Dim
		open, close, showEmpty = " · ", "", false
	} else if nested {
		title = cmp.Or(t.Name, title)
		open, close, showEmpty = " ", "", false
		if detail == "" && t.Arguments != "{}" {
			detail = t.Arguments
		}
	}
	if p.outputsExpanded && t.Arguments != "" && t.Arguments != "{}" && t.Interaction == "" {
		detail = t.Arguments
	}
	if nested {
		style = tui.Bold + toolColor(t)
	}
	heading := []tui.Span{{Text: tui.SingleLine(title), Style: style}}
	if detail != "" || showEmpty {
		detail = strings.ReplaceAll(tui.Clean(detail), "\n", " ")
		heading = append(heading, tui.Span{Text: open, Style: tui.Dim})
		if t.Shell() || t.Name == "exec_command" {
			heading = append(heading, shellSpans(detail)...)
		} else {
			heading = append(heading, tui.Span{Text: detail, Style: ""})
		}
		heading = append(heading, tui.Span{Text: close, Style: tui.Dim})
	} else {
		close = ""
	}
	inner := width
	if !nested {
		inner = callWidth(width)
	}
	rows := p.SpanRows(heading, inner)
	status := toolStatus(t, now, nested)
	if !nested {
		p.addInterruptHint(status, inner)
	}
	if !p.outputsExpanded && !nested && t.Interaction == "" {
		rows = p.callPreview(rows, status, close, inner)
	} else {
		rows = p.appendCallStatus(rows, status, inner)
	}
	if !nested {
		p.markCall(rows, t, width, now)
	}
	return rows
}

func callStatusWidth(status []tui.Span) int {
	needed := 0
	for _, item := range status {
		needed += 3 + tui.Width(item.Text)
	}
	return needed
}

// Keep the shortcut with the elapsed time, even when a long command wraps.
func (p *painter) addInterruptHint(status []tui.Span, width int) {
	if p.interruptHint != "" && len(status) != 0 && callStatusWidth(status)-3+tui.Width(p.interruptHint) <= width {
		status[len(status)-1].Text += p.interruptHint
	}
}

// Keep the status inside the two-row command preview, even on narrow screens.
func (p *painter) callPreview(rows []string, status []tui.Span, close string, width int) []string {
	if callStatusWidth(status) > width+3 {
		status = status[:1]
		status[0].Text = tui.Truncate(status[0].Text, width)
	}
	room := width - callStatusWidth(status)
	if len(rows) > 2 || len(rows) == 2 && tui.Width(tui.StripStyles(rows[1])) > room {
		suffix := "…" + close
		rows = rows[:2]
		if room < tui.Width(suffix) {
			rows = rows[:1]
			room = width
		}
		last := len(rows) - 1
		rows[last] = ansi.Truncate(rows[last], room-tui.Width(suffix), "") + p.Style(tui.Dim, tui.Truncate(suffix, room))
	}
	return p.appendCallStatus(rows, status, width)
}

// Move the whole summary to the next row if it won't fit after the arguments.
func (p *painter) appendCallStatus(rows []string, status []tui.Span, width int) []string {
	if len(status) == 0 {
		return rows
	}
	room := width - tui.Width(tui.StripStyles(rows[len(rows)-1]))
	if room < callStatusWidth(status) {
		room = 0
	}
	for _, item := range status {
		size := tui.Width(item.Text)
		if size+3 > room {
			rows = append(rows, p.SpanRows([]tui.Span{item}, width)...)
			room = width - size
			continue
		}
		rows[len(rows)-1] += p.Style(tui.Dim, " · ") + p.Style(item.Style, item.Text)
		room -= 3 + size
	}
	return rows
}

func callWidth(width int) int {
	if width < 4 {
		return width
	}
	return width - 2
}

func (p *painter) markCall(rows []string, t session.ToolActivity, width int, now time.Time) {
	if width < 4 {
		return
	}
	marker, color := "●", toolColor(t)
	switch {
	case t.Active():
		marker, color = p.indicator(now), tui.Dim
	case t.Interaction != "":
		marker, color = "•", tui.Dim
	case t.Background():
		color = tui.Accent
	case t.Status == "cancelled":
		marker = "○"
	}
	rows[0] = p.Style(color, marker) + " " + rows[0]
	for i := 1; i < len(rows); i++ {
		rows[i] = "  " + rows[i]
	}
}

func outputPrefix(width int) string {
	if width < 6 {
		return ""
	}
	return "  └ "
}

func (p *painter) toolOutputRows(t session.ToolActivity, width int) []string {
	prefix := outputPrefix(width)
	width -= tui.Width(prefix)
	tail := t.Shell() || t.Name == "exec_command"
	unseen := t.Omitted > 0 || tail && t.OutputBytes > int64(len(t.Output))
	output := outputLines(strings.TrimSuffix(t.Output, "\n"), width)
	var notes []string
	if t.OutputIncomplete {
		notes = append(notes, outputLines("Output may be incomplete.", width)...)
	}
	if t.OutputSaveError != "" {
		notes = append(notes, outputLines("Saving output failed: "+t.OutputSaveError, width)...)
	}
	failure := strings.TrimRight(t.Error, "\r\n")
	redundantExit := t.ExitCode != nil && failure == fmt.Sprintf("exit %d", *t.ExitCode)
	visible := p.outputsExpanded || p.previewLines == nil || *p.previewLines > 0
	redundantCancel := t.Status == "cancelled" && (failure == "Interrupted" || failure == "Command stopped")
	shownInOutput := visible && strings.HasPrefix(t.Output, failure)
	if failure != "" && !redundantCancel && !redundantExit && !shownInOutput {
		notes = append(notes, outputLines(failure, width)...)
		if !p.outputsExpanded && p.previewLines != nil && t.ErrorRef != "" && len(notes) > 0 {
			last := len(notes) - 1
			notes[last] = tui.Truncate(notes[last]+"…", width)
		}
	}
	if len(notes) == 0 && t.Output == "" && !unseen && t.Status == "succeeded" && t.Interaction == "" {
		notes = outputLines("(no output)", width)
	}
	if !p.outputsExpanded {
		const previewRows = 2
		if p.previewLines != nil {
			output = p.outputPreview(output, width, *p.previewLines, tail, unseen)
		} else if len(notes) >= previewRows || t.ErrorRef != "" && len(notes) > 0 {
			// Keep errors visible even when the command also produced output.
			notes = p.outputPreview(notes, width, previewRows, false, unseen || len(output) > 0 || t.ErrorRef != "")
			output = nil
		} else {
			output = p.outputPreview(output, width, previewRows-len(notes), tail, unseen)
		}
	}
	lines := append(output, notes...)
	if t.Interaction != "" && t.Input != "" {
		lines = append(outputLines(t.Input, width), lines...)
	}
	indent := strings.Repeat(" ", tui.Width(prefix))
	for i, line := range lines {
		if width == 1 {
			line = tui.Truncate(line, width)
		}
		lines[i] = p.Style(tui.Dim, prefix+line)
		prefix = indent
	}
	return lines
}

func outputLines(text string, width int) []string {
	var lines []string
	if text != "" {
		for _, r := range tui.Wrap(tui.Clean(text), width) {
			lines = append(lines, r.Text)
		}
	}
	return lines
}

func (p *painter) outputPreview(lines []string, width, limit int, tail, unseen bool) []string {
	if limit == 0 {
		return nil
	}
	if !unseen && len(lines) <= limit {
		return lines
	}
	hidden := 0
	if !unseen {
		hidden = len(lines) - limit
	}
	if tail {
		lines = lines[max(0, len(lines)-limit):]
	} else {
		lines = lines[:min(limit, len(lines))]
	}
	if p.previewLines == nil && len(lines) != 0 {
		// Keep the omission marker inside the default preview.
		edge := len(lines) - 1
		if tail {
			edge = 0
		}
		if room := width - tui.Width(lines[edge]) - 2; room > 0 {
			lines[edge] += "  " + outputMarker(room, hidden)
		} else {
			lines[edge] = tui.Truncate(lines[edge]+"…", width)
		}
		return lines
	}
	marker := outputMarker(width, hidden)
	if tail {
		return append([]string{marker}, lines...)
	}
	return append(lines, marker)
}

func outputMarker(width, hidden int) string {
	if hidden > 0 {
		label := "… " + stepCount(hidden, "more line")
		if tui.Width(label) <= width {
			return label
		}
	}
	return "…"
}
