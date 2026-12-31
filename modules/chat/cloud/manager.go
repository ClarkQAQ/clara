package conversation

import (
	"context"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
)

type ManagedPlan struct {
	MessageID   string   `json:"message_id"`
	State       string   `json:"state"`
	TurnID      string   `json:"turn_id,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	BlocksQueue bool     `json:"blocks_queue,omitempty"`
	Actions     []string `json:"actions,omitempty"`
}

func (p *ManagedPlan) ForModel(refs chatlog.ModelMessageReferences) *ManagedPlan {
	if p == nil {
		return nil
	}
	result := *p
	result.MessageID = refs.Reference(p.MessageID)
	return &result
}

func PlanActionsEnabled(ctx context.Context, client *ent.Client, chat *ent.Conversation) (bool, error) {
	if chat.Archived || chat.Locked || chat.Paused {
		return false, nil
	}
	busy, err := client.Conversation.Query().Where(conv.IDEQ(chat.ID), conv.Or(runevents.ConversationBusy(), conv.HasRunsWith(runevents.UnconfirmedRun()))).Exist(ctx)
	return !busy, err
}

func DescribeManagedPlan(row *ent.ConversationPlan, planMode, actionable bool) *ManagedPlan {
	if row == nil {
		return nil
	}
	plan := &ManagedPlan{MessageID: row.ID, State: row.State, TurnID: row.TurnID, Summary: row.Summary, BlocksQueue: row.State == checkpoint.PlanPending}
	if actionable {
		switch row.State {
		case checkpoint.PlanPending:
			if planMode {
				plan.Actions = []string{"approve", "revise"}
			}
			plan.Actions = append(plan.Actions, "discard")
		case checkpoint.PlanPaused, checkpoint.PlanBlocked:
			plan.Actions = []string{"resume", "discard"}
		}
	}
	return plan
}
