package terminal

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	session "clara/internal/store/code"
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
		return red
	case "running":
		return accent
	case "background":
		return purple
	default:
		return dim
	}
}

func toolStatus(t session.ToolActivity, now time.Time, script bool) []span {
	var spans []span
	switch t.Status {
	case "failed":
		hasExit := t.ExitCode != nil && *t.ExitCode != 0
		if script || !hasExit {
			spans = append(spans, span{"failed", red})
		}
		if hasExit {
			spans = append(spans, span{fmt.Sprintf("exit %d", *t.ExitCode), red})
		}
	case "background", "cancelled":
		if !script {
			spans = append(spans, span{t.Status, dim})
		}
	}
	if duration := toolTime(t, now); duration != "" {
		spans = append(spans, span{duration, dim})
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
		code := strings.TrimSuffix(clean(t.Code()), "\n")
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
	width := p.width - len(p.toolIndent(parent))
	script := p.toolBody(parent, width, parent.Active())
	if !p.outputsExpanded && !script.incomplete && checklistOnlyScript(parent, children) {
		return nil
	}
	count := max(parent.CallCount, len(children))
	status := []span{{stepCount(count, "call"), dim}}
	status = append(status, toolStatus(parent, now, true)...)
	p.addInterruptHint(status, callWidth(width))
	rows := p.appendCallStatus(slices.Clone(script.code), status, callWidth(width))
	if !p.outputsExpanded && len(rows) > 3 {
		label := status[0]
		if parent.Status == "failed" {
			label = span{"failed", red}
		}
		rows = append(slices.Clone(script.code), p.style(label.style, truncate(label.text, callWidth(width))))
	}
	p.markCall(rows, parent, width, now)
	if !p.outputsExpanded {
		parent.OutputIncomplete = script.incomplete
		if result, style := p.scriptResultPreview(parent, children); result != "" {
			prefix := outputPrefix(width)
			rows = append(rows, p.style(style, prefix+truncate(result, width-widthOf(prefix))))
		}
		return append(rows, "")
	}
	indent := strings.Repeat(" ", widthOf(outputPrefix(width)))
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
	width := p.width - len(p.toolIndent(activity))
	body := p.toolBody(activity, width, activity.Active())
	activity.Arguments = body.arguments
	rows := p.callRows(activity, now, width, false)
	rows = append(rows, body.output...)
	return append(rows, "")
}

func (p *painter) callRows(t session.ToolActivity, now time.Time, width int, nested bool) []string {
	title, detail := toolTitle(t), toolDetail(t)
	style, open, close := bold, "(", ")"
	_, showEmpty := toolPresentations[t.Name]
	if t.Interaction != "" {
		title, detail, style = t.Title, t.Detail, dim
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
		style = bold + toolColor(t)
	}
	heading := []span{{singleLine(title), style}}
	if detail != "" || showEmpty {
		detail = strings.ReplaceAll(clean(detail), "\n", " ")
		heading = append(heading, span{open, dim})
		if t.Shell() || t.Name == "exec_command" {
			heading = append(heading, shellSpans(detail)...)
		} else {
			heading = append(heading, span{detail, ""})
		}
		heading = append(heading, span{close, dim})
	} else {
		close = ""
	}
	inner := width
	if !nested {
		inner = callWidth(width)
	}
	rows := p.spanRows(heading, inner)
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

func callStatusWidth(status []span) int {
	needed := 0
	for _, item := range status {
		needed += 3 + widthOf(item.text)
	}
	return needed
}

// Keep the shortcut with the elapsed time, even when a long command wraps.
func (p *painter) addInterruptHint(status []span, width int) {
	if p.interruptHint != "" && len(status) != 0 && callStatusWidth(status)-3+widthOf(p.interruptHint) <= width {
		status[len(status)-1].text += p.interruptHint
	}
}

// Keep the status inside the two-row command preview, even on narrow screens.
func (p *painter) callPreview(rows []string, status []span, close string, width int) []string {
	if callStatusWidth(status) > width+3 {
		status = status[:1]
		status[0].text = truncate(status[0].text, width)
	}
	room := width - callStatusWidth(status)
	if len(rows) > 2 || len(rows) == 2 && widthOf(stripStyles(rows[1])) > room {
		suffix := "…" + close
		rows = rows[:2]
		if room < widthOf(suffix) {
			rows = rows[:1]
			room = width
		}
		last := len(rows) - 1
		rows[last] = ansi.Truncate(rows[last], room-widthOf(suffix), "") + p.style(dim, truncate(suffix, room))
	}
	return p.appendCallStatus(rows, status, width)
}

// Move the whole summary to the next row if it won't fit after the arguments.
func (p *painter) appendCallStatus(rows []string, status []span, width int) []string {
	if len(status) == 0 {
		return rows
	}
	room := width - widthOf(stripStyles(rows[len(rows)-1]))
	if room < callStatusWidth(status) {
		room = 0
	}
	for _, item := range status {
		size := widthOf(item.text)
		if size+3 > room {
			rows = append(rows, p.spanRows([]span{item}, width)...)
			room = width - size
			continue
		}
		rows[len(rows)-1] += p.style(dim, " · ") + p.style(item.style, item.text)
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
		marker, color = p.indicator(now), dim
	case t.Interaction != "":
		marker, color = "•", dim
	case t.Background():
		color = accent
	case t.Status == "cancelled":
		marker = "○"
	}
	rows[0] = p.style(color, marker) + " " + rows[0]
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
	width -= widthOf(prefix)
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
		if !p.outputsExpanded && p.previewLines != nil && t.ErrorRef != "" {
			notes = append(notes, p.outputHint(width, 0))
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
	indent := strings.Repeat(" ", widthOf(prefix))
	for i, line := range lines {
		if width == 1 {
			line = truncate(line, width)
		}
		lines[i] = p.style(dim, prefix+line)
		prefix = indent
	}
	return lines
}

func outputLines(text string, width int) []string {
	var lines []string
	if text != "" {
		for _, r := range wrap(clean(text), width) {
			lines = append(lines, r.text)
		}
	}
	return lines
}

func (p *painter) outputPreview(lines []string, width, limit int, tail, unseen bool) []string {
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
		// Keep the expansion hint inside the default preview.
		edge := len(lines) - 1
		if tail {
			edge = 0
		}
		if room := width - widthOf(lines[edge]) - 2; room > 0 {
			lines[edge] += "  " + p.outputHint(room, hidden)
		} else {
			lines[edge] = truncate(lines[edge]+"…", width)
		}
		return lines
	}
	hint := p.outputHint(width, hidden)
	if tail {
		return append([]string{hint}, lines...)
	}
	return append(lines, hint)
}

func (p *painter) outputHint(width, hidden int) string {
	what := "more output"
	if hidden > 0 {
		what = fmt.Sprintf("%d more line", hidden)
		if hidden > 1 {
			what += "s"
		}
	}
	key := cmp.Or(p.outputKey, "Ctrl+O")
	for _, hint := range []string{"… " + what + " · " + key + " to expand", "… " + key, key} {
		if widthOf(hint) <= width {
			return hint
		}
	}
	return "…"
}
