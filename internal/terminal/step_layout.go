package terminal

import (
	"iter"
	"time"

	session "clara/internal/store/code"
)

type displayBlock struct {
	cell     session.Cell
	children []session.ToolActivity
	folded   []session.Cell
}

// Sibling scripts can overlap. Attach calls by identity, preserving start order.
func (p *painter) blocks(cells []session.Cell) iter.Seq[displayBlock] {
	return func(yield func(displayBlock) bool) {
		scripts := make(map[string][]session.ToolActivity)
		for _, c := range cells {
			if t := c.Tool; t != nil && t.Name == "codemode" && t.ScriptID != "" {
				scripts[scriptKey(*t)] = nil
			}
		}
		for _, c := range cells {
			if t := c.Tool; t != nil && t.ParentToolCallID != "" {
				key := scriptKey(*t)
				if _, ok := scripts[key]; ok {
					scripts[key] = append(scripts[key], *t)
				}
			}
		}
		for i := 0; i < len(cells); {
			c := cells[i]
			i++
			b := displayBlock{cell: c}
			if key := stepKey(c); key != "" && p.folded(key) {
				start, id := i-1, p.section(key)
				for i < len(cells) && p.section(stepKey(cells[i])) == id {
					i++
				}
				b.folded = cells[start:i]
			} else if c.Tool != nil {
				children, ok := scripts[scriptKey(*c.Tool)]
				if ok && c.Tool.ParentToolCallID != "" {
					continue
				}
				b.children = children
			}
			if !yield(b) {
				return
			}
		}
	}
}

func (b displayBlock) rows(p *painter, now time.Time) []string {
	if len(b.folded) != 0 {
		return p.sectionSummary(b.folded)
	}
	if t := b.cell.Tool; t != nil {
		if len(b.children) != 0 && !p.folded(scriptKey(*t)) {
			return p.scriptRows(*t, b.children, now)
		}
		return p.stepDetail(*t, now)
	}
	return p.cellRows(b.cell)
}

func (p *painter) paintCells(cells []session.Cell) {
	now := time.Now()
	for b := range p.blocks(cells) {
		if rows := b.rows(p, now); len(rows) > 0 {
			p.commit(rows...)
		}
	}
}

func toolCells(group []session.ToolActivity) []session.Cell {
	cells := make([]session.Cell, len(group))
	for i := range group {
		cells[i] = session.Cell{Kind: "tool", Tool: &group[i]}
	}
	return cells
}

func (p *painter) toolGroupRows(group []session.ToolActivity, now time.Time, hint string) ([]string, bool) {
	if len(group) == 0 {
		return nil, false
	}
	if n := len(p.history); n > 0 && p.folded(group[0].Key()) && p.section(stepKey(p.history[n-1])) == p.section(group[0].Key()) {
		return nil, false
	}
	// Only the last running top-level call needs the interrupt shortcut.
	var current *session.ToolActivity
	for i := range group {
		if group[i].Active() && group[i].ParentToolCallID == "" {
			current = &group[i]
		}
	}
	var rows []string
	for b := range p.blocks(toolCells(group)) {
		if b.cell.Tool == current {
			p.interruptHint = hint
		}
		rows = append(rows, b.rows(p, now)...)
		p.interruptHint = ""
	}
	return rows, current != nil
}

// Cursor motion cannot reach native scrollback. Replace the changed suffix
// in place when possible, otherwise replay the conversation on the main screen.
func (a *app) toggleOutputs() {
	p := &a.view
	p.outputsExpanded = !p.outputsExpanded
	p.liveTools = nil
	a.dirty = true
	if a.reflow || p.archivedTurns != 0 || p.livePrefix > 0 {
		a.reflow = true
		return
	}
	now := time.Now()
	var replacement []string
	rewind := 0
	changed := false
	for b := range p.blocks(p.history) {
		expandable := b.cell.Tool != nil || b.cell.Kind == session.ThoughtKind
		if !changed && !expandable {
			continue
		}
		rows := b.rows(p, now)
		old := rows
		if expandable {
			p.outputsExpanded = !p.outputsExpanded
			old = b.rows(p, now)
			p.outputsExpanded = !p.outputsExpanded
		}
		if !changed {
			for len(old) > 0 && len(rows) > 0 && old[0] == rows[0] {
				old, rows = old[1:], rows[1:]
			}
			if len(old) == 0 && len(rows) == 0 {
				continue
			}
			changed = true
		}
		rewind += len(old)
		if rewind+len(a.committedRows) > p.visible {
			a.reflow = true
			return
		}
		replacement = append(replacement, rows...)
	}
	if !changed {
		return
	}
	rewind += len(a.committedRows)
	a.committedRows = nil
	p.erase()
	for range rewind {
		p.buf.WriteString("\x1b[A\x1b[2K")
	}
	p.visible -= rewind
	p.commit(replacement...)
}
