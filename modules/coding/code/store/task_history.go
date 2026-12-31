package code

import (
	"context"
	"encoding/json"
	"strings"

	ent "clara/ent/code"
	"clara/ent/code/sessionturn"
	"clara/ent/code/taskrecord"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/tool/subagent"
	"clara/pkg/util/errs"
	entsql "entgo.io/ent/dialect/sql"
)

func (s *Store) RecordTask(ctx context.Context, e subagent.Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var turnID string
	if s.data.Active != nil {
		turnID = s.data.Active.ID
	} else if n := len(s.data.Turns); n > 0 {
		turnID = s.data.Turns[n-1]
	}
	if s.db == nil || turnID == "" {
		return nil
	}
	return s.db.TaskRecord.Create().SetTaskID(e.ID).SetTurnID(turnID).SetBody(string(body)).Exec(ctx)
}

func (s *Store) TaskHistory(ctx context.Context, req appwire.Request) (appwire.TaskPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.SessionID != s.data.Meta.ID || s.db == nil {
		return appwire.TaskPage{}, errs.ErrNotFound
	}
	var active string
	if s.data.Active != nil {
		active = s.data.Active.ID
	}
	return readTaskHistory(ctx, s.db, req, active)
}

func TaskHistoryPage(ctx context.Context, home string, req appwire.Request) (appwire.TaskPage, error) {
	if !ValidID(req.SessionID) {
		return appwire.TaskPage{}, errs.ErrNotFound
	}
	db, err := openDatabase(ctx, home, false)
	if err != nil {
		return appwire.TaskPage{}, err
	}
	defer db.Close()
	return readTaskHistory(ctx, db, req, "")
}

func readTaskHistory(ctx context.Context, db *ent.Client, req appwire.Request, active string) (appwire.TaskPage, error) {
	if req.TaskID == "" || req.TaskBefore < 0 || req.TaskAfter < 0 || (req.TaskBefore > 0 && req.TaskAfter > 0) {
		return appwire.TaskPage{}, errs.New(errs.CodeInvalidArgument, "invalid task history cursor")
	}
	query := db.TaskRecord.Query().Where(taskrecord.TaskIDEQ(req.TaskID), func(s *entsql.Selector) {
		links := entsql.Table(sessionturn.Table)
		linked := entsql.In(s.C(taskrecord.FieldTurnID), entsql.Select(links.C(sessionturn.FieldTurnID)).From(links).Where(entsql.EQ(links.C(sessionturn.FieldSessionID), req.SessionID)))
		if active != "" {
			linked = entsql.Or(linked, entsql.EQ(s.C(taskrecord.FieldTurnID), active))
		}
		s.Where(linked)
	})
	if req.TaskBefore > 0 {
		query.Where(taskrecord.IDLT(req.TaskBefore))
	}
	if req.TaskAfter > 0 {
		query.Where(taskrecord.IDGT(req.TaskAfter)).Order(ent.Asc(taskrecord.FieldID))
	} else {
		query.Order(ent.Desc(taskrecord.FieldID))
	}
	rows, err := query.Limit(appwire.TaskPageSize + 1).All(ctx)
	if err != nil {
		return appwire.TaskPage{}, err
	}
	return appwire.TaskHistory(rows, req.TaskAfter > 0, func(row *ent.TaskRecord) appwire.TaskRecord {
		return appwire.TaskRecord{Sequence: row.ID, Text: taskEventText(row.Body)}
	}), nil
}

func taskEventText(body string) string {
	if !strings.Contains(body, `"runtime_mode":"ultra"`) {
		return body
	}
	var event map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &event) != nil || string(event["runtime_mode"]) != `"ultra"` {
		return body
	}
	event["runtime_mode"], _ = json.Marshal(core.Swarm)
	updated, err := json.Marshal(event)
	if err != nil {
		return body
	}
	return string(updated)
}

func (t *Turn) normalizeRuntime() {
	t.RuntimeMode = core.NormalizeRuntime(t.RuntimeMode)
	for i, cell := range t.Cells {
		if cell.Kind == "team" {
			t.Cells[i].Text = taskEventText(cell.Text)
		}
	}
}

// SubagentReceipt looks up the latest delivery marker or result of this turn.
func (s *Store) SubagentReceipt(ctx context.Context, callID string) (subagent.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil || s.data.Active == nil {
		return subagent.Event{}, errs.ErrNotFound
	}
	body, err := s.db.TaskRecord.Query().Where(taskrecord.TurnIDEQ(s.data.Active.ID), taskrecord.BodyHasPrefix(subagent.SubagentRecordPrefix(callID))).
		Order(ent.Desc(taskrecord.FieldID)).Select(taskrecord.FieldBody).First(ctx)
	if err != nil {
		return subagent.Event{}, err
	}
	var e subagent.Event
	err = json.Unmarshal([]byte(body.Body), &e)
	return e, err
}
