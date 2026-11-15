package server

import (
	"context"
	"encoding/json"

	"clara-cloud/internal/db/query"
	v1 "clara-cloud/internal/rpc/clara/v1"
)

func timelineTurnFiles(ctx context.Context, q *query.Queries, conversation query.Conversation, page []query.Message, turnIDs string) ([]*v1.TurnFiles, error) {
	legacyIDs, legacyGroups, err := timelineLegacyFileGroups(ctx, q, conversation, page)
	if err != nil {
		return nil, err
	}
	legacy, err := json.Marshal(legacyIDs)
	if err != nil {
		return nil, err
	}
	rows, err := q.TimelineFileMessages(ctx, query.TimelineFileMessagesParams{
		ConversationID: conversation.ID, TurnIds: turnIDs, LegacyFileIds: string(legacy),
	})
	if err != nil {
		return nil, err
	}
	var groups []*v1.TurnFiles
	linked := make(map[string]*v1.TurnFiles)
	for _, row := range rows {
		group := linked[row.TurnID]
		if row.TurnID == "" {
			group = legacyGroups[row.ID]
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

func timelineLegacyFileGroups(ctx context.Context, q *query.Queries, conversation query.Conversation, page []query.Message) ([]string, map[string]*v1.TurnFiles, error) {
	onPage := make(map[string]bool)
	var first, last int64
	for _, row := range page {
		if row.TurnID != "" {
			continue
		}
		switch row.Role {
		case "user", "channel", "clara", "assistant", "attachment":
			onPage[row.ID] = true
			if first == 0 {
				first = row.Sequence
			}
			last = row.Sequence
		}
	}
	if first == 0 {
		return nil, nil, nil
	}
	rows, err := q.TimelineLegacyFileGroupRows(ctx, query.TimelineLegacyFileGroupRowsParams{
		ConversationID: conversation.ID, FirstMessage: first, LastMessage: last,
	})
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
		if start != 0 && (start <= boundary && row.Sequence > boundary || assistant != "" && row.Role != "attachment") {
			finish()
		}
		if start == 0 {
			start = row.Sequence
		}
		if row.Role == "assistant" {
			assistant = row.ID
		}
		tail = row.ID
		if row.HasFiles != 0 {
			fileIDs = append(fileIDs, row.ID)
		}
		if onPage[row.ID] {
			visibleIDs = append(visibleIDs, row.ID)
		}
	}
	finish()
	return ids, groups, nil
}
