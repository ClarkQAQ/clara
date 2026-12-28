package terminal

import (
	"slices"

	session "clara/internal/store/code"
)

func savedTurnCells(turn session.Turn, resumed bool) []session.Cell {
	var cells []session.Cell
	if !turn.Internal {
		cells = append(cells, session.Cell{Kind: "user", Text: turn.Prompt})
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
		cells = append(cells, session.Cell{Kind: planCompletedKind, Text: planCompletedLabel})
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
