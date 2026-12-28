package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

var errSleeping = errors.New("run waiting for a scheduled wake")

func validRuntime(mode string, personal bool) bool {
	return core.ValidRuntime(mode) && (!personal || mode == "")
}

func (s *Service) turnRuntime(ctx context.Context, j job, state *checkpoint, tasks *tool.TaskScope) *tool.Runtime {
	if j.runtimeMode != "" && state.Runtime == nil {
		state.Runtime = &tool.RuntimeState{}
	}
	runtime := &tool.Runtime{Mode: j.runtimeMode, Planning: j.inPlanMode(), State: state.Runtime, Tasks: tasks}
	runtime.Pending = func(ctx context.Context) (bool, error) {
		return hasWaitingInput(ctx, s.DB.Client, j.turn)
	}
	runtime.Emit = func(ctx context.Context, current tool.RuntimeState) error {
		if j.planID != "" {
			switch current.Phase {
			case "needs_work", "waiting":
				state.PlanOutcome, state.PlanSummary = "", ""
			case "blocked":
				state.PlanOutcome, state.PlanSummary = planBlocked, current.Detail
			}
		}
		return s.emitRunning(ctx, j, "runtime", promptJSON(current))
	}
	runtime.Plan = func() (string, string, error) {
		if j.planID == "" {
			checklist, err := (persistentPlan{s: s, j: j}).GetPlan(ctx)
			return "", promptJSON(checklist), err
		}
		status := state.PlanOutcome
		if status == "" {
			status = "active"
		}
		row, err := s.DB.ConversationPlan.Get(ctx, j.planID)
		if err != nil {
			return "", "", err
		}
		return status, row.Markdown + "\n" + string(row.Checklist), nil
	}
	return runtime
}

// A worker can recover the parent checkpoint, but its previous local children are gone.
func (s *Service) recoverTeam(ctx context.Context, tx *ent.Tx, j job, state *checkpoint) error {
	events, err := tx.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindEQ("team")).Order(ent.Asc(event.FieldID)).Select(event.FieldBody).Strings(ctx)
	if err != nil {
		return err
	}
	active := map[string]tool.TaskEvent{}
	for _, raw := range events {
		var item tool.TaskEvent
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
			item.At = now()
		}
		item.Kind, item.Text = "cancelled", "The worker restarted before this agent returned a result."
		if err := insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "team", promptJSON(item)); err != nil {
			return err
		}
		paths = append(paths, item.Path)
	}
	if len(paths) != 0 {
		msg := model.NewUserMessage("These local agents were interrupted by a restart: " + strings.Join(paths, ", ") + ". Inspect the shared workspace for partial changes, verify effects and continue only the remaining work.")
		msg.Metadata = &model.MessageMetadata{Kind: "context"}
		state.appendPendingInputs(msg)
		return writeCheckpoint(ctx, s.DB, tx, j, state)
	}
	return nil
}

func (s *Service) wakeRuntime(ctx context.Context, tx *ent.Tx, j job, current *tool.RuntimeState) error {
	current.WakeAt, current.Phase, current.Detail = 0, "running", ""
	if err := tx.Run.UpdateOneID(j.turn).SetWakeAt(0).Exec(ctx); err != nil {
		return err
	}
	event := tool.RuntimeState{Phase: current.Phase, Round: current.Round}
	return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "runtime", promptJSON(event))
}

func (s *Service) recoverSubagent(j job) func(context.Context, model.ToolCall) (any, error) {
	return tool.SubagentRecovery(func(ctx context.Context, callID string) (tool.TaskEvent, error) {
		record, err := s.DB.Event.Query().Where(event.ConversationIDEQ(j.conversation), event.TurnIDEQ(j.turn), event.KindEQ("team.detail"),
			event.BodyHasPrefix(tool.SubagentRecordPrefix(callID))).Order(ent.Desc(event.FieldID)).Select(event.FieldBody).First(ctx)
		if err != nil {
			return tool.TaskEvent{}, err
		}
		var e tool.TaskEvent
		err = json.Unmarshal([]byte(record.Body), &e)
		return e, err
	})
}
