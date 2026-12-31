package automation

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/automationmessage"
	"clara/ent/cloud/automationrun"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/pkg/util/id"
)

type AutomationRunSummary struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	ScheduledAt int64  `json:"scheduled_at"`
	FinishedAt  int64  `json:"finished_at,omitempty"`
}

func (s *Service) Runs(ctx context.Context, account, rule, before string) ([]AutomationRunSummary, string, error) {
	var values []AutomationRunSummary
	var next string
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		if _, err := OwnedAutomation(ctx, tx.Client(), account, rule); err != nil {
			return err
		}
		query := tx.AutomationRun.Query().Where(automationrun.AccountIDEQ(account), automationrun.AutomationIDEQ(rule))
		if before != "" {
			cursor, err := query.Clone().Where(automationrun.IDEQ(before)).Only(ctx)
			if err != nil {
				return err
			}
			query.Where(automationrun.Or(automationrun.ScheduledAtLT(cursor.ScheduledAt), automationrun.And(automationrun.ScheduledAtEQ(cursor.ScheduledAt), automationrun.IDLT(before))))
		}
		rows, err := query.Where(automationrun.Not(automationrun.HasAutomationMessagesWith(automationmessage.DeletedAtGT(0)))).
			Order(ent.Desc(automationrun.FieldScheduledAt, automationrun.FieldID)).Limit(AutomationMessagePageSize + 1).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		if len(rows) > AutomationMessagePageSize {
			rows = rows[:AutomationMessagePageSize]
			next = rows[len(rows)-1].ID
		}
		values = make([]AutomationRunSummary, len(rows))
		for i, row := range rows {
			state := "pending"
			if row.Delivered {
				state = "delivered"
			}
			values[i] = AutomationRunSummary{ID: row.ID, ScheduledAt: row.ScheduledAt, State: state}
		}
		agent, err := tx.ResidentAgent.Query().Where(residentagent.AccountIDEQ(account)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		keys := make([]string, 0, 2*len(rows))
		index := make(map[string]int, 2*len(rows))
		for i, item := range rows {
			key := id.Derive("event", "resident", agent.ConversationID+":automation:"+item.ID)
			inbox := id.Derive("event", "resident", agent.ConversationID+":"+AutomationInbox+":"+item.ID)
			keys = append(keys, key, inbox)
			index[key], index[inbox] = i, i
		}
		events, err := tx.ResidentEvent.Query().Where(residentevent.AgentIDEQ(agent.ID), residentevent.KindIn("automation", AutomationInbox), residentevent.KeyIn(keys...)).
			Select(residentevent.FieldKey, residentevent.FieldRunID, residentevent.FieldDelivered).All(ctx)
		if err != nil {
			return err
		}
		var runIDs []string
		for _, event := range events {
			if event.RunID != "" {
				runIDs = append(runIDs, event.RunID)
			}
		}
		if len(runIDs) == 0 {
			return nil
		}
		runs, err := tx.Run.Query().Where(run.IDIn(runIDs...), run.ConversationIDEQ(agent.ConversationID)).
			Select(run.FieldID, run.FieldState, run.FieldFinishedAt).All(ctx)
		if err != nil {
			return err
		}
		byID := make(map[string]*ent.Run, len(runs))
		for _, r := range runs {
			byID[r.ID] = r
		}
		for _, event := range events {
			if r := byID[event.RunID]; r != nil {
				item := &values[index[event.Key]]
				// An event assigned to an existing run can remain unread when the run finishes.
				if r.State == run.StateCompleted && !event.Delivered {
					continue
				}
				item.State = string(r.State)
				item.FinishedAt = r.FinishedAt
			}
		}
		return nil
	})
	return values, next, err
}
