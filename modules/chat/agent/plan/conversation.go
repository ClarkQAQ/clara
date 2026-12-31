package plan

import (
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	runevents "clara/internal/selected/chat/cloud/events"
	turnstate "clara/internal/selected/chat/cloud/turn"
	plantool "clara/pkg/tool/plan"
)

type Store struct {
	Events *runevents.Service
	Job    turnstate.Job
}

func (p Store) GetPlan(ctx context.Context) (plantool.State, error) {
	var plan plantool.State
	if p.Job.PlanID != "" {
		row, err := p.Events.DB.ConversationPlan.Get(ctx, p.Job.PlanID)
		if err != nil {
			return plan, err
		}
		if len(row.Checklist) == 0 {
			return plan, nil
		}
		return plan, json.Unmarshal(row.Checklist, &plan)
	}
	row, err := p.Events.DB.Event.Query().Where(event.ConversationIDEQ(p.Job.Conversation), event.KindEQ("plan")).
		Order(ent.Desc(event.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	return plan, json.Unmarshal([]byte(row.Body), &plan)
}

func (p Store) SetPlan(ctx context.Context, plan plantool.State) error {
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return p.Events.EmitRunning(ctx, p.Job, "plan", string(raw))
}
