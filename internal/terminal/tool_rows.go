package terminal

import (
	"cmp"
	"fmt"
	"strings"
	"time"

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
			spans = append(spans, span{" · ", dim}, span{"failed", red})
		}
		if hasExit {
			spans = append(spans, span{fmt.Sprintf(" · exit %d", *t.ExitCode), red})
		}
	case "background", "cancelled":
		if !script {
			spans = append(spans, span{" · " + t.Status, dim})
		}
	}
	if duration := toolTime(t, now); duration != "" {
		spans = append(spans, span{" · " + duration, dim})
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
	code := strings.TrimSuffix(clean(t.Code()), "\n")
	if t.Name == "codemode" && !p.outputsExpanded {
		body.code = p.scriptSourcePreview(code, width)
		body.incomplete = t.OutputIncomplete
	} else {
		if code != "" {
			body.code = p.appendCodeRows(nil, code, width)
		}
		if t.Name == "codemode" && width >= 3 {
			width -= 2
		}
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
	margin, rail := "  ", "│ "
	if p.width < 6 {
		margin = ""
	}
	width := p.width - len(margin)
	if width < 3 {
		rail = ""
	}
	inner := max(1, width-widthOf(rail))
	script := p.toolBody(parent, width, parent.Active())
	count := max(parent.CallCount, len(children))
	rows := p.scriptHeading(parent, count, width, now)
	rows = append(rows, script.code...)
	bodyStart := len(rows)
	end := p.style(dim, "└")
	if p.outputsExpanded {
		if len(children) != 0 {
			rows = append(rows, "")
		}
		for _, child := range children {
			call := p.toolBody(child, inner, parent.Active())
			child.Arguments = call.arguments
			rows = append(rows, p.callRows(child, now, inner, true)...)
			rows = append(rows, call.output...)
		}
		if len(script.output) != 0 {
			rows = append(rows, "")
			rows = append(rows, script.output...)
		}
	} else {
		parent.OutputIncomplete = script.incomplete
		if result, style := p.scriptResultPreview(parent, children); result != "" && width >= 3 {
			end += " " + p.style(style, truncate(result, inner))
		}
	}
	for i, line := range rows {
		if i >= bodyStart {
			if line == "" {
				line = p.style(dim, strings.TrimSpace(rail))
			} else {
				line = p.style(dim, rail) + line
			}
		}
		rows[i] = margin + line
	}
	return append(rows, margin+end, "")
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
		if t.Name == "bash" || t.Name == "exec_command" {
			heading = append(heading, shellSpans(detail)...)
		} else {
			heading = append(heading, span{detail, ""})
		}
		heading = append(heading, span{close, dim})
	}
	heading = append(heading, toolStatus(t, now, nested)...)
	if nested || width < 4 {
		return p.spanRows(heading, width)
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
	rows := p.spanRows(heading, width-2)
	rows[0] = p.style(color, marker) + " " + rows[0]
	for i := 1; i < len(rows); i++ {
		rows[i] = "  " + rows[i]
	}
	return rows
}

func (p *painter) toolOutputRows(t session.ToolActivity, width int) []string {
	prefix := ""
	if t.Name != "codemode" && width >= 6 {
		prefix = "  └ "
	}
	width -= widthOf(prefix)
	var lines []string
	add := func(text string) {
		for _, line := range wrap(clean(text), width) {
			lines = append(lines, line.text)
		}
	}
	if t.Interaction != "" && t.Input != "" {
		add(t.Input)
	}
	tail := t.Name == "bash"
	unseen := t.Omitted > 0 || tail && t.OutputBytes > int64(len(t.Output))
	lines = append(lines, p.outputPreview(t.Output, width, tail, unseen)...)
	if t.OutputIncomplete {
		add("Output may be incomplete.")
	}
	if t.OutputSaveError != "" {
		add("Saving output failed: " + t.OutputSaveError)
	}
	failure := strings.TrimRight(t.Error, "\r\n")
	redundantExit := t.ExitCode != nil && failure == fmt.Sprintf("exit %d", *t.ExitCode)
	visible := p.outputsExpanded || p.previewLines == nil || *p.previewLines > 0
	redundantCancel := t.Status == "cancelled" && (failure == "Interrupted" || failure == "Command stopped")
	shownInOutput := visible && strings.HasPrefix(t.Output, failure)
	if failure != "" && !redundantCancel && !redundantExit && !shownInOutput {
		add(failure)
		if !p.outputsExpanded && t.ErrorRef != "" {
			lines = append(lines, p.outputHint(width, 0))
		}
	}
	if len(lines) == 0 && t.Output == "" && t.Status == "succeeded" && t.Interaction == "" {
		add("(no output)")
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

func (p *painter) outputPreview(text string, width int, tail, unseen bool) []string {
	text = strings.TrimSuffix(clean(text), "\n")
	var lines []string
	if text != "" {
		for _, r := range wrap(text, width) {
			lines = append(lines, r.text)
		}
	}
	if p.outputsExpanded {
		return lines
	}
	limit := 5
	if tail {
		limit = 10
	}
	if p.previewLines != nil {
		limit = *p.previewLines
	}
	if !unseen && len(lines) <= limit {
		return lines
	}
	hidden := 0
	if !unseen {
		hidden = len(lines) - limit
	}
	hint := p.outputHint(width, hidden)
	if tail {
		return append([]string{hint}, lines[max(0, len(lines)-limit):]...)
	}
	return append(lines[:min(limit, len(lines))], hint)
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
