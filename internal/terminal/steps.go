package terminal

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	session "clara/internal/store/code"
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
	return "script:" + t.ScriptID + ":" + parent
}

func (p *painter) liveStep(t session.ToolActivity, group []session.ToolActivity) {
	p.rememberStep(t.Key(), group)
	if p.liveSteps == nil {
		p.liveSteps = map[string]bool{}
	}
	p.liveSteps[p.section(t.Key())] = true
	if t.Name == "codemode" && t.ScriptID != "" {
		p.liveSteps[scriptKey(t)] = t.Active()
	}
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
	if folded, ok := p.folds[p.section(key)]; ok {
		return folded
	}
	return !p.expandSteps || !p.liveSteps[p.section(key)]
}

func (a *app) toggleSteps(id string) {
	p := &a.view
	if id == "" {
		if n := len(a.toolGroup); n > 0 {
			id = a.toolGroup[n-1].Key()
		} else {
			for _, cell := range slices.Backward(p.history) {
				if id = stepKey(cell); id != "" {
					break
				}
			}
		}
	}
	if id == "" {
		return
	}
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
			add(scriptKey(*t), "  ", "Script · "+singleLine(t.Code()))
		}
	}
	for _, cell := range a.view.history {
		visit(cell)
	}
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
	if activity.ParentToolCallID != "" && p.width >= 6 {
		return "  "
	}
	return ""
}

func (p *painter) foldedStepRows(title, status string, details ...string) []string {
	marker, style := markerFor("activity")
	prefix, arrow := marker+" ", " ▸"
	if p.width < 5 {
		prefix, arrow = "", ""
	}
	available := p.width - widthOf(prefix) - widthOf(arrow)
	title = singleLine(title)
	var metadata strings.Builder
	if status != "" {
		if widthOf(title+" · "+status) > available {
			title, details = status, nil
		} else {
			metadata.WriteString(" · " + status)
		}
	}
	title = truncate(title, available)
	available -= widthOf(title) + widthOf(metadata.String())
	for _, detail := range details {
		if detail == "" {
			continue
		}
		part := " · " + detail
		available -= widthOf(part)
		if available < 0 {
			break
		}
		metadata.WriteString(part)
	}
	return []string{p.style(style, prefix) + title + p.style(dim, metadata.String()+arrow), ""}
}

func stepDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Millisecond {
		return "<1 ms"
	}
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return elapsedCompact(d)
}

func (p *painter) stepRows(activity session.ToolActivity, now time.Time) []string {
	if p.folded(activity.Key()) {
		if p.section(activity.Key()) != activity.Key() {
			return nil
		}
		var calls string
		if activity.Name == "codemode" && activity.CallCount > 0 {
			calls = stepCount(activity.CallCount, "call")
		}
		return p.foldedStepRows(toolTitle(activity), "", calls)
	}
	return p.stepDetail(activity, now)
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
		duration := time.Duration(activity.DurationMS) * time.Millisecond
		return p.foldedStepRows("Script", status, stepCount(activity.CallCount, "call"), stepDuration(duration))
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
	clear(p.liveSteps)
	if len(cells) == 0 {
		return
	}
	if n := len(p.history); n > 0 && stepKey(p.history[n-1]) != "" {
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
	if p.folded(stepKey(cells[0])) {
		p.commit(p.sectionSummary(cells)...)
		return
	}
	for _, cell := range cells {
		p.commit(p.cellRows(cell)...)
	}
}

func (p *painter) sectionSummary(cells []session.Cell) []string {
	var steps, scripts, commands, others, failed, cancelled int
	var start, end time.Time
	for _, cell := range cells {
		from, to := cell.ThoughtAt, cell.ThoughtAt
		if t := cell.Tool; t != nil {
			if t.ParentToolCallID != "" {
				continue
			}
			switch t.Name {
			case "codemode":
				scripts++
			case "bash", "exec_command":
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
			from, to = t.Started, t.Finished
		}
		if start.IsZero() || !from.IsZero() && from.Before(start) {
			start = from
		}
		if to.After(end) {
			end = to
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
		title = "Code Mode"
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
