package subagent

import (
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
)

func (s *Service) RecoverSubagent(j turnstate.Job) func(context.Context, model.ToolCall) (any, error) {
	return subagent.SubagentRecovery(func(ctx context.Context, callID string) (subagent.Event, error) {
		record, err := s.DB.Event.Query().Where(event.ConversationIDEQ(j.Conversation), event.TurnIDEQ(j.Turn), event.KindEQ("team.detail"),
			event.BodyHasPrefix(subagent.SubagentRecordPrefix(callID))).Order(ent.Desc(event.FieldID)).Select(event.FieldBody).First(ctx)
		if err != nil {
			return subagent.Event{}, err
		}
		var e subagent.Event
		err = json.Unmarshal([]byte(record.Body), &e)
		return e, err
	})
}
