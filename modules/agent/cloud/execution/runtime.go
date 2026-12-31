package execution

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
	"clara/pkg/tool/run"
	"clara/pkg/tool/subagent"
)

var errSleeping = errors.New("run waiting for a scheduled wake")

// A worker can recover the parent checkpoint, but its previous local children are gone.
func (s *Service) recoverTeam(ctx context.Context, tx *ent.Tx, j turnstate.Job, state *checkpoint.State) error {
	events, err := tx.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("team")).Order(ent.Asc(event.FieldID)).Select(event.FieldBody).Strings(ctx)
	if err != nil {
		return err
	}
	active := map[string]subagent.Event{}
	for _, raw := range events {
		var item subagent.Event
		if json.Unmarshal([]byte(raw), &item) != nil {
			continue
		}
		switch item.Kind {
		case "started", "followup":
			active[item.ID] = item
		case "completed", "failed", "cancelled":
			delete(active, item.ID)
		}
	}
	var paths []string
	for _, item := range active {
		if item.At != 0 {
			item.At = host.Now()
		}
		item.Kind, item.Text = "cancelled", "The worker restarted before this agent returned a result."
		if err := runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "team", host.PromptJSON(item)); err != nil {
			return err
		}
		paths = append(paths, item.Path)
	}
	if len(paths) != 0 {
		msg := model.NewUserMessage("These local agents were interrupted by a restart: " + strings.Join(paths, ", ") + ". Inspect the shared workspace for partial changes, verify effects and continue only the remaining work.")
		msg.Metadata = &model.MessageMetadata{Kind: "context"}
		state.AppendPendingInputs(msg)
		return checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, state)
	}
	return nil
}

func (s *Service) wakeRuntime(ctx context.Context, tx *ent.Tx, j turnstate.Job, current *run.State) error {
	current.WakeAt, current.Phase, current.Detail = 0, "running", ""
	if err := tx.Run.UpdateOneID(j.Turn).SetWakeAt(0).Exec(ctx); err != nil {
		return err
	}
	event := run.State{Phase: current.Phase, Round: current.Round}
	return runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "runtime", host.PromptJSON(event))
}
