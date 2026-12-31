package chatapi

import (
	"cmp"
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	v1 "clara/internal/rpc/cloud/v1"
)

func timelineTurnFiles(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation, page []*ent.Message, turnIDs []string) ([]*v1.TurnFiles, error) {
	var groups []*v1.TurnFiles
	byID := make(map[string]*v1.TurnFiles)
	groupFor := func(id string) *v1.TurnFiles {
		if byID[id] == nil {
			byID[id] = &v1.TurnFiles{GroupId: id}
			groups = append(groups, byID[id])
		}
		return byID[id]
	}
	var inherited []string
	for _, row := range page {
		if row.TurnID != "" || row.DisplayGroupID == "" {
			continue
		}
		group := groupFor(row.DisplayGroupID)
		if len(group.MessageIds) == 0 {
			inherited = append(inherited, row.DisplayGroupID)
		}
		group.MessageIds = append(group.MessageIds, row.Key)
	}
	if len(turnIDs) == 0 && len(inherited) == 0 {
		return nil, nil
	}
	rows, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation.ID), message.RoleEQ("assistant"), message.AttachmentNotNil(),
		message.Or(message.TurnIDIn(turnIDs...), message.And(message.TurnIDEQ(""), message.DisplayGroupIDIn(inherited...)))).
		Order(ent.Asc(message.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		group := groupFor(cmp.Or(row.TurnID, row.DisplayGroupID))
		group.Messages = append(group.Messages, asMessage(row))
	}
	return groups, nil
}
