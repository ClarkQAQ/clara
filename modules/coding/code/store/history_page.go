package code

import (
	"context"
	"database/sql"
	"encoding/json"

	ent "clara/ent/code"
	entsession "clara/ent/code/session"
	"clara/ent/code/sessionturn"
	entturn "clara/ent/code/turn"
	"clara/pkg/appwire"
	"clara/pkg/util/errs"
	entsql "entgo.io/ent/dialect/sql"
)

// HistoryTurn reads one visible turn regardless of the current history page.
func HistoryTurn(ctx context.Context, home, id, runID string) (*Turn, error) {
	db, err := openDatabase(ctx, home, false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	row, err := db.Turn.Query().Where(entturn.IDEQ(runID), entturn.HasSessionsWith(entsession.IDEQ(id))).
		Select(entturn.FieldTranscript).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, errs.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var turn Turn
	if err := json.Unmarshal(row.Transcript, &turn); err != nil {
		return nil, err
	}
	turn.normalizeRuntime()
	return &turn, nil
}

type HistoryMeta struct {
	Meta
	ModelChanges []appwire.ModelChange
}

// HistoryPage reads the visible transcript without taking a session writer lock
// or restoring the model checkpoint and its media.
func HistoryPage(ctx context.Context, home, id string, before int) (HistoryMeta, []Turn, int, error) {
	var meta HistoryMeta
	if !ValidID(id) || before < -1 {
		return meta, nil, 0, errs.ErrNotFound
	}
	db, err := openDatabase(ctx, home, false)
	if err != nil {
		return meta, nil, 0, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return meta, nil, 0, err
	}
	defer tx.Rollback()
	row, err := tx.Session.Query().Where(entsession.IDEQ(id)).Select(entsession.FieldMetadata, entsession.FieldModelChanges).Only(ctx)
	if ent.IsNotFound(err) {
		return meta, nil, 0, errs.ErrNotFound
	}
	if err != nil {
		return meta, nil, 0, err
	}
	meta.Meta, err = decodeMeta(row.Metadata)
	if err != nil {
		return meta, nil, 0, err
	}
	links := tx.SessionTurn.Query().Where(sessionturn.SessionIDEQ(id))
	count, err := links.Count(ctx)
	if err != nil {
		return meta, nil, 0, err
	}
	if before == -1 || before > count {
		before = count
	}
	const pageTurns = 20
	const pageBytes = 2 << 20
	ids, err := links.Order(sessionturn.ByPosition(entsql.OrderDesc())).Limit(pageTurns).Offset(count - before).
		Select(sessionturn.FieldTurnID).Strings(ctx)
	if err != nil {
		return meta, nil, 0, err
	}
	var turns []Turn
	total := 0
	for _, runID := range ids {
		row, err := tx.Turn.Query().Where(entturn.IDEQ(runID)).Select(entturn.FieldTranscript).Only(ctx)
		if ent.IsNotFound(err) {
			return meta, nil, 0, sql.ErrNoRows
		}
		if err != nil {
			return meta, nil, 0, err
		}
		body := row.Transcript
		if len(turns) > 0 && total+len(body) > pageBytes {
			break
		}
		var turn Turn
		if err := json.Unmarshal(body, &turn); err != nil {
			return meta, nil, 0, err
		}
		turn.normalizeRuntime()
		meta.applyConvertedPlan(&turn, before-len(turns)-1)
		turns = append(turns, turn)
		total += len(body)
	}
	if before == count && len(turns) > 0 && !meta.PlanWorkflowInitialized {
		meta.adoptLegacyPlan(turns[0])
	}
	start := before - len(turns)
	for _, change := range sentModelChanges(row.ModelChanges, count) {
		if change.AfterTurn >= start && (change.AfterTurn < before || change.AfterTurn == count && before == count) {
			meta.ModelChanges = append(meta.ModelChanges, change)
		}
	}
	return meta, turns, start, nil
}
