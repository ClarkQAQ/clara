package server

import (
	"context"
	"math"

	"clara-cloud/ent"
	"clara-cloud/ent/message"
	v1 "clara-cloud/internal/rpc/clara/v1"
)

func timelineTurnFiles(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation, page []*ent.Message, turnIDs []string) ([]*v1.TurnFiles, error) {
	legacyIDs, legacyGroups, err := timelineLegacyFileGroups(ctx, tx, conversation, page)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation.ID), message.RoleIn("attachment", "assistant"),
		message.Or(message.TurnIDIn(turnIDs...), message.KeyIn(legacyIDs...))).Order(ent.Asc(message.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	var groups []*v1.TurnFiles
	linked := make(map[string]*v1.TurnFiles)
	for _, row := range rows {
		if !hasTimelineFiles(row) {
			continue
		}
		group := linked[row.TurnID]
		if row.TurnID == "" {
			group = legacyGroups[row.Key]
		} else if group == nil {
			group = &v1.TurnFiles{GroupId: row.TurnID}
			linked[row.TurnID] = group
		}
		if group == nil {
			continue
		}
		if len(group.Messages) == 0 {
			groups = append(groups, group)
		}
		group.Messages = append(group.Messages, asMessage(row))
	}
	return groups, nil
}

func hasTimelineFiles(row *ent.Message) bool {
	attachments := string(row.Attachments)
	return row.Role == "attachment" || (row.Role == "assistant" && attachments != "" && attachments != "[]" && attachments != "null")
}

func timelineLegacyFileGroups(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation, page []*ent.Message) ([]string, map[string]*v1.TurnFiles, error) {
	onPage := make(map[string]bool)
	var first, last int64
	for _, row := range page {
		if row.TurnID != "" {
			continue
		}
		switch row.Role {
		case "user", "channel", "clara", "assistant", "attachment":
			onPage[row.Key] = true
			if first == 0 {
				first = row.ID
			}
			last = row.ID
		}
	}
	if first == 0 {
		return nil, nil, nil
	}
	relevant := tx.Message.Query().Where(message.ConversationIDEQ(conversation.ID),
		message.RoleIn("user", "channel", "clara", "assistant", "attachment"))
	boundaryRows := relevant.Clone().Where(message.Or(message.TurnIDNEQ(""), message.RoleEQ("assistant")))
	lower, err := boundaryRows.Clone().Where(message.IDLT(first)).Order(ent.Desc(message.FieldID)).Offset(1).FirstID(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, nil, err
	}
	upper, err := boundaryRows.Where(message.IDGT(last)).Order(ent.Asc(message.FieldID)).Offset(1).FirstID(ctx)
	if ent.IsNotFound(err) {
		upper = math.MaxInt64
	} else if err != nil {
		return nil, nil, err
	}
	rows, err := relevant.Where(message.IDGTE(lower), message.IDLTE(upper)).Order(ent.Asc(message.FieldID)).
		Select(message.FieldID, message.FieldKey, message.FieldTurnID, message.FieldRole, message.FieldAttachments).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	groups := make(map[string]*v1.TurnFiles)
	var assistant, tail string
	var start int64
	var fileIDs, visibleIDs []string
	finish := func() {
		if len(fileIDs) > 0 && len(visibleIDs) > 0 {
			groupID := assistant
			if groupID == "" {
				groupID = tail
			}
			group := &v1.TurnFiles{GroupId: "legacy:" + groupID, MessageIds: visibleIDs}
			for _, id := range fileIDs {
				groups[id] = group
			}
			ids = append(ids, fileIDs...)
		}
		start, assistant, tail, fileIDs, visibleIDs = 0, "", "", nil, nil
	}
	for _, row := range rows {
		if row.TurnID != "" {
			finish()
			continue
		}
		boundary := conversation.BranchAfterMessageSequence
		if start != 0 && (start <= boundary && row.ID > boundary || assistant != "" && row.Role != "attachment") {
			finish()
		}
		if start == 0 {
			start = row.ID
		}
		if row.Role == "assistant" {
			assistant = row.Key
		}
		tail = row.Key
		if hasTimelineFiles(row) {
			fileIDs = append(fileIDs, row.Key)
		}
		if onPage[row.Key] {
			visibleIDs = append(visibleIDs, row.Key)
		}
	}
	finish()
	return ids, groups, nil
}
