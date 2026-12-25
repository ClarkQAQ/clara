package code

import (
	"context"
	"database/sql"
	"errors"

	ent "clara/ent/code"
	"clara/ent/code/transcriptmessage"
	"clara/pkg/appwire"
	"clara/pkg/util/errs"
)

// WorkflowMessages reads only the chosen completed turns, in branch order.
// Previewing a skill never backfills legacy history or writes a checkpoint.
func (s *Store) WorkflowMessages(ctx context.Context, ids []string) ([]appwire.VisibleMessage, error) {
	if len(ids) == 0 {
		return nil, errors.New("select a completed turn")
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	s.mu.Lock()
	db, sessionID, turns := s.db, s.data.Meta.ID, s.data.Turns
	s.mu.Unlock()
	if db == nil {
		return nil, errs.ErrNotFound
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var result []appwire.VisibleMessage
	for _, id := range turns {
		if !selected[id] {
			continue
		}
		delete(selected, id)
		turn, err := s.readTurn(ctx, tx.Turn, id)
		if err != nil {
			return nil, err
		}
		if turn.Status != "completed" || turn.Internal || !turn.Archived {
			return nil, errors.New("select a completed turn with original messages")
		}
		messages, err := tx.TranscriptMessage.Query().Where(transcriptmessage.TurnIDEQ(id)).Order(ent.Asc(transcriptmessage.FieldID)).All(ctx)
		if err != nil {
			return nil, err
		}
		reply := false
		for _, m := range messages {
			if m.Role == "" {
				continue
			}
			if m.Coverage != "complete" {
				return nil, errors.New("the selected turn has incomplete messages")
			}
			if m.Role == "assistant" && m.Kind != "question" && m.Body != "" {
				reply = true
			}
			result = append(result, appwire.VisibleMessage{Position: appwire.MessagePosition{SessionID: sessionID, TurnID: id, Sequence: m.ID}, Role: m.Role, Kind: m.Kind, Text: m.Body, Coverage: m.Coverage, Attachments: m.Attachments, QuestionItemIDs: m.QuestionItemIds})
		}
		if !reply {
			return nil, errors.New("select a turn with a completed reply")
		}
	}
	if len(selected) > 0 {
		return nil, errs.ErrNotFound
	}
	return result, nil
}
