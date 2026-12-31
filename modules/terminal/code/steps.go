package terminal

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

func stepKey(c session.Cell) string {
	if c.Tool != nil {
		return c.Tool.Key()
	}
	if c.Kind == session.ThoughtKind {
		return "thought:" + strconv.FormatInt(c.ThoughtAt.UnixNano(), 10)
	}
	return ""
}

func scriptKey(t session.ToolActivity) string {
	if t.ScriptID == "" {
		return ""
	}
	parent := t.ParentToolCallID
	if parent == "" {
		parent = t.CallID
	}
	run, _, ok := strings.Cut(t.ID, ":")
	if !ok {
		run = ""
	}
	return "script:" + run + ":" + t.ScriptID + ":" + parent
}

// Each uninterrupted group between messages has its own fold state. Use the first
// activity's key so finishing a tool or appending a sibling cannot reset the fold.
func (p *painter) section(key string) string {
	if id := p.stepIDs[key]; id != "" {
		return id
	}
	return key
}

func (p *painter) rememberStep(key string, active []session.ToolActivity) {
	if p.stepIDs == nil {
		p.stepIDs = map[string]string{}
	}
	if p.stepIDs[key] != "" {
		return
	}
	id := key
	if len(active) > 0 {
		id = p.section(active[0].Key())
	} else if n := len(p.history); n > 0 {
		if previous := stepKey(p.history[n-1]); previous != "" {
			id = p.section(previous)
		}
	}
	p.stepIDs[key] = id
}

func (p *painter) folded(key string) bool {
	return p.folds[p.section(key)]
}

func (a *app) toggleSteps(id string) {
	p := &a.view
	if p.folds == nil {
		p.folds = map[string]bool{}
	}
	p.folds[p.section(id)] = !p.folded(id)
	a.reflow = true
}

func (a *app) chooseSteps() {
	p := &picker{kind: "steps", title: "Execution steps"}
	seen := map[string]bool{}
	add := func(id, indent, label string) {
		marker := "▾ "
		if a.view.folded(id) {
			marker = "▸ "
		}
		p.items = append(p.items, choice{id: id, label: indent + marker + label})
	}
	visit := func(cell session.Cell) {
		if a.view.hiddenThought(cell) {
			return
		}
		id := a.view.section(stepKey(cell))
		if id == "" {
			return
		}
		if !seen[id] {
			label := "Thought · " + summaryTitle(cell.Text)
			if t := cell.Tool; t != nil {
				label = strings.TrimSpace(toolTitle(*t) + " " + toolDetail(*t))
			}
			add(id, "", label)
			seen[id] = true
		}
		if t := cell.Tool; t != nil && t.Name == "codemode" && t.ScriptID != "" && !a.view.folded(id) {
			add(scriptKey(*t), "  ", "Script · "+tui.SingleLine(t.Code()))
		}
	}
	a.view.eachHistory(func(cells []session.Cell) {
		for _, cell := range cells {
			visit(cell)
		}
	})
	for _, t := range a.toolGroup {
		visit(session.Cell{Tool: &t})
	}
	if len(p.items) == 0 {
		a.hint = "No execution steps"
		return
	}
	p.selected = len(p.items) - 1
	a.picker = p
}

func (p *painter) toolIndent(activity session.ToolActivity) string {
	if activity.ParentToolCallID != "" && p.Width >= 6 {
		return "  "
	}
	return ""
}

func (p *painter) foldedStepRows(title, status string, details ...string) []string {
	marker, style := markerFor("activity")
	prefix, arrow := marker+" ", " ▸"
	if p.Width < 5 {
		prefix, arrow = "", ""
	}
	available := p.Width - tui.Width(prefix) - tui.Width(arrow)
	title = tui.SingleLine(title)
	var metadata strings.Builder
	if status != "" {
		if tui.Width(title+" · "+status) > available {
			title, details = status, nil
		} else {
			metadata.WriteString(" · " + status)
		}
	}
	title = tui.Truncate(title, available)
	available -= tui.Width(title) + tui.Width(metadata.String())
	for _, detail := range details {
		if detail == "" {
			continue
		}
		part := " · " + detail
		available -= tui.Width(part)
		if available < 0 {
			break
		}
		metadata.WriteString(part)
	}
	return []string{p.Style(style, prefix) + title + p.Style(tui.Dim, metadata.String()+arrow), ""}
}

func stepDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Millisecond {
		return "<1ms"
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return elapsedCompact(d)
}

func (p *painter) stepDetail(activity session.ToolActivity, now time.Time) []string {
	if key := scriptKey(activity); key != "" && p.folded(key) {
		if activity.ParentToolCallID != "" {
			return nil
		}
		status := activity.Status
		if status == "succeeded" {
			status = ""
		}
		return p.foldedStepRows("Script", status, stepCount(activity.CallCount, "call"), toolTime(activity, now))
	}
	rows := p.toolRows(activity, now)
	if indent := p.toolIndent(activity); indent != "" {
		for i, line := range rows {
			if line != "" {
				rows[i] = indent + line
			}
		}
	}
	return rows
}

func (a *app) commitSteps(cells []session.Cell) {
	p := &a.view
	if len(cells) == 0 {
		return
	}
	if n := len(p.history); n > 0 && p.folded(stepKey(p.history[n-1])) {
		a.reflow = true
	}
	for _, cell := range cells {
		if p.rememberCell(cell) {
			a.reflow = true
		}
	}
	if a.reflow {
		return
	}
	p.paintCells(cells)
}

func (p *painter) sectionSummary(cells []session.Cell) []string {
	var steps, scripts, commands, others, failed, cancelled int
	var start, end time.Time
	for _, cell := range cells {
		if p.hiddenThought(cell) {
			continue
		}
		if t := cell.Tool; t != nil {
			if t.ParentToolCallID != "" {
				continue
			}
			switch t.Name {
			case "codemode":
				scripts++
			case "shell", "bash", "exec_command":
				commands++
			default:
				others++
			}
			switch t.Status {
			case "failed":
				failed++
			case "cancelled":
				cancelled++
			}
			if !t.Started.IsZero() && (start.IsZero() || t.Started.Before(start)) {
				start = t.Started
			}
			if t.Finished.After(end) {
				end = t.Finished
			}
		}
		steps++
	}
	if steps == 0 {
		return nil
	}
	var words []string
	for _, item := range []struct {
		n    int
		noun string
	}{{scripts, "script"}, {commands, "command"}, {others, "tool"}} {
		if item.n > 0 {
			words = append(words, stepCount(item.n, item.noun))
		}
	}
	var status []string
	if failed > 0 {
		status = append(status, fmt.Sprintf("%d failed", failed))
	}
	if cancelled > 0 {
		status = append(status, fmt.Sprintf("%d cancelled", cancelled))
	}
	title := "Thought"
	var details []string
	if scripts > 0 && len(words) == 1 {
		title = scriptTitle
		details = append(details, words[0])
	} else if len(words) > 0 {
		title = "Ran " + strings.Join(words, ", ")
	}
	if len(words) > 1 || steps > 1 && steps > scripts+commands+others {
		details = append(details, stepCount(steps, "step"))
	}
	if !start.IsZero() && !end.IsZero() {
		details = append(details, stepDuration(end.Sub(start)))
	}
	return p.foldedStepRows(title, strings.Join(status, " · "), details...)
}

func stepCount(count int, noun string) string {
	if count != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", count, noun)
}
