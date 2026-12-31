package terminal

import (
	"iter"
	"time"

	session "clara/internal/selected/coding/code/store"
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
