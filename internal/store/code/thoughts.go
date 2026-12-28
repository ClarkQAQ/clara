package code

import (
	"context"
	"slices"
	"strings"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

// Thoughts tracks only the visible streams for the current model attempt.
type Thoughts []thought

type thought struct {
	ID      string
	Started time.Time `json:",omitzero"`
	Text    []byte    `json:",omitempty"`
	Summary bool      `json:",omitempty"`
	Done    bool      `json:",omitempty"`
}

func (s Thoughts) Clone() Thoughts {
	out := slices.Clone(s)
	for i := range out {
		out[i].Text = slices.Clone(out[i].Text)
	}
	return out
}

// Observe returns a completed display cell once per reasoning block. Summaries
// are cumulative snapshots, often also emitted as ordinary deltas.
func (s *Thoughts) Observe(event core.Event, part model.StreamPart) Cell {
	id := part.ID
	if id == "" {
		id = part.ProviderMetadata.ReasoningItemID
	}
	index := slices.IndexFunc(*s, func(t thought) bool { return t.ID == id })
	if index < 0 {
		index = len(*s)
		*s = append(*s, thought{ID: id})
	}
	t := &(*s)[index]
	if event.Kind == "reasoning_start" {
		*t = thought{ID: id, Started: event.At}
	}
	if t.Done {
		return Cell{}
	}
	summary := strings.TrimSpace(strings.Join(part.ProviderMetadata.ReasoningSummary, "\n"))
	if summary != "" {
		t.Text = append(t.Text[:0], summary...)
		t.Summary = true
	} else if !t.Summary && event.Kind != "reasoning_end" {
		t.Text = append(t.Text, part.Delta...)
	}
	if event.Kind != "reasoning_end" {
		return Cell{}
	}
	cell := t.cell(event.At)
	t.Text = nil
	t.Done = cell.Text != ""
	// ACP continues to receive only the public summary on reasoning_end.
	cell.ThoughtLocal = summary == ""
	return cell
}

func (t thought) cell(at time.Time) Cell {
	return Cell{Kind: ThoughtKind, ThoughtStarted: t.Started, ThoughtAt: at, ThoughtLocal: true, Text: strings.TrimSpace(string(t.Text))}
}

func (s Thoughts) Pending(at time.Time) []Cell {
	var cells []Cell
	for _, t := range s {
		if cell := t.cell(at); cell.Text != "" {
			cells = append(cells, cell)
		}
	}
	return cells
}

func (t *Turn) appendThought(cell Cell, store *Store) {
	if cell.Text == "" {
		return
	}
	if !cell.ThoughtLocal {
		cell.ThoughtLocal = slices.ContainsFunc(t.StreamedCells, func(i int) bool {
			c := t.Cells[i]
			return c.Kind == ThoughtKind && !c.ThoughtLocal
		})
	}
	full := cell.Text
	if store != nil && (t.Bytes >= maxDisplayBytes || len(t.Cells) >= maxDisplayCells) {
		cell.Text = ""
		cell.ThoughtLocal = true
		t.Cells = append(t.Cells, cell)
	} else if stored := t.append(ThoughtKind, full); stored != nil {
		cell.Text = stored.Text
		*stored = cell
	} else {
		return
	}
	i := len(t.Cells) - 1
	if store != nil && cell.Text != full {
		ref, err := store.Put(context.Background(), full)
		if err == nil {
			t.Cells[i].ThoughtRef = ref
		} else {
			t.Cells[i].Text = strings.TrimSuffix(cell.Text, displayTruncatedSuffix) + "\n[Full thought unavailable]"
			t.Bytes += len(t.Cells[i].Text) - len(cell.Text)
		}
	}
	t.StreamedCells = append(t.StreamedCells, i)
}

func (c Cell) ThoughtText(home string) string {
	if c.ThoughtRef != "" {
		if text, err := (&Store{home: home}).Get(context.Background(), c.ThoughtRef); err == nil {
			return text
		}
		return strings.TrimSuffix(c.Text, displayTruncatedSuffix) + "\n[Full thought unavailable]"
	}
	return c.Text
}
