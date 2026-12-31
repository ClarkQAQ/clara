package terminal

import (
	"iter"
	"slices"

	session "clara/internal/selected/coding/code/store"
)

func promptCell(text string, images []session.Attachment) session.Cell {
	return session.Cell{Kind: "user", Text: text, Attachments: images}
}

// Preserve source indices for stream recovery. Older turns have only tool records.
func displayCells(turn session.Turn) iter.Seq2[int, session.Cell] {
	return func(yield func(int, session.Cell) bool) {
		hasChecklist := slices.ContainsFunc(turn.Cells, func(cell session.Cell) bool { return cell.Checklist != nil })
		for i, cell := range turn.Cells {
			// A delivered prompt and its attachment details are stored separately.
			if cell.Kind == "user" && i+1 < len(turn.Cells) {
				next := turn.Cells[i+1]
				if next.Kind == "attachments" && next.SubmissionID == cell.SubmissionID {
					cell.Attachments = next.Attachments
				}
			}
			if hasChecklist && isChecklistTool(cell.Tool) && cell.Tool.Status == "succeeded" {
				continue
			}
			if !yield(i, cell) {
				return
			}
		}
	}
}

func savedTurnCells(turn session.Turn, resumed bool) []session.Cell {
	var cells []session.Cell
	if !turn.Internal {
		cells = append(cells, promptCell(turn.Prompt, turn.Attachments))
	}
	if !resumed && len(turn.Attachments) != 0 {
		cells = append(cells, session.Cell{Kind: "attachments", Attachments: slices.Clone(turn.Attachments)})
	}
	for _, cell := range displayCells(turn) {
		if !resumed || resumeTranscriptCell(cell) {
			cells = append(cells, cell)
		}
	}
	if turn.PlanCompleted {
		cells = append(cells, planCompletedCell(turn))
	}
	return cells
}

// Evict only at a saved turn boundary. Uncheckpointed rows stay in memory.
func (p *painter) archiveThrough(turns int) {
	if p.sourceBytes <= 32<<20 || p.archive == nil || turns <= p.archivedTurns {
		return
	}
	p.archivedTurns = turns
	p.droppedCells += len(p.history)
	p.history = nil
	p.sourceBytes = 0
}

func (p *painter) eachHistory(visit func([]session.Cell)) {
	if s := p.archive; s != nil && p.archivedTurns > 0 {
		boundary := transcriptBoundaries(s.Meta(), s.Compactions(), s.GoalMarkers(), s.ModelChanges())
		for i := range p.archivedTurns {
			visit(boundary(i))
			turn, err := s.ReadTurn(i)
			if err != nil {
				visit([]session.Cell{{Kind: "error", Text: "[Unavailable turn]"}})
				continue
			}
			visit(savedTurnCells(turn, i < p.resumedTurns))
		}
	}
	visit(p.history)
}

func (p *painter) paintHistory() {
	p.eachHistory(p.paintCells)
}
