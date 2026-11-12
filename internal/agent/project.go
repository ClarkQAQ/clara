package agent

import (
	"context"
	"database/sql"
	"encoding/json"

	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
)

func requireSharedMemory(ctx context.Context, q *query.Queries, account, conversation string) error {
	scope, err := q.ConversationMemoryScope(ctx, query.ConversationMemoryScopeParams{AccountID: account, ID: conversation})
	if err == nil && scope != "" {
		return sql.ErrNoRows
	}
	return err
}

func readProject(ctx context.Context, q *query.Queries, account, project string) (query.SidebarGroup, error) {
	if project == "" {
		return query.SidebarGroup{}, nil
	}
	return q.OwnedSidebarGroup(ctx, query.OwnedSidebarGroupParams{AccountID: account, ID: project})
}

func workspaceRoot(project query.SidebarGroup) string {
	if project.ID != "" && project.WorkspaceAccess == 0 {
		return agentfs.ProjectRoot(project.ID)
	}
	return ""
}

func RebaseProjectContext(ctx context.Context, tx *sql.Tx, conversation string, project query.SidebarGroup) error {
	q := query.New(tx)
	working, err := q.AgentWorkingContext(ctx, conversation)
	if err != nil {
		return err
	}
	root := workspaceRoot(project)
	rows, err := q.ProjectContextMessages(ctx, query.ProjectContextMessagesParams{ConversationID: conversation, ProjectWorkspace: flag(root != "")})
	if err != nil {
		return err
	}
	first := len(rows)
	bytes := 0
	for first > 0 {
		row := rows[first-1]
		bytes += len(row.Body) + len(row.Attachments)
		if bytes > 1<<20 && first != len(rows) {
			break
		}
		first--
	}
	history := make([]model.Message, 0, len(rows)-first)
	for _, row := range rows[first:] {
		header := messageHeader{id: row.ID, event: row.Role, channel: row.ChannelID, createdAt: row.CreatedAt}
		message, err := visibleHistoryMessage(header, row.Body, row.Attachments, root)
		if err != nil {
			return err
		}
		history = append(history, message)
	}
	if err := replaceAgentHistory(ctx, tx, conversation, working.Version, history); err != nil {
		return err
	}
	if err := q.ResetAgentContextFloor(ctx, conversation); err != nil {
		return err
	}
	if err := q.ClearProjectTurnCheckpoints(ctx, conversation); err != nil {
		return err
	}
	if err := q.ClearProjectGoalSummary(ctx, conversation); err != nil {
		return err
	}
	if err := insertEvent(ctx, tx, conversation, "", "plan", "{}"); err != nil {
		return err
	}
	if project.MemoryMode == "project" {
		pending, err := q.AgentCancelableDelegations(ctx, query.AgentCancelableDelegationsParams{ConversationID: conversation})
		if err != nil || len(pending) == 0 {
			return err
		}
		if err := cancelDelegations(ctx, tx, conversation, "", "会话已移入仅项目记忆的项目"); err != nil {
			return err
		}
		item, err := q.Conversation(ctx, query.ConversationParams{AccountID: project.AccountID, ID: conversation})
		if err != nil {
			return err
		}
		if err := q.BumpAgentQueue(ctx, query.BumpAgentQueueParams{UpdatedAt: item.UpdatedAt, ID: conversation}); err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, "", "queue", "")
	}
	return nil
}

func visibleHistoryMessage(header messageHeader, body, attachments, root string) (model.Message, error) {
	if header.event == "assistant" {
		return model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: body}}}, nil
	}
	text, err := withAttachments(body, attachments, root)
	return model.NewUserMessage(header.forConversation().prepend(text)), err
}

func visibleAttachments(files []MessageAttachment, root string) []MessageAttachment {
	if root == "" {
		return files
	}
	visible := make([]MessageAttachment, 0, len(files))
	for _, file := range files {
		if name, allowed := agentfs.WorkspaceName(root, file.Path); allowed {
			file.Path = name
			visible = append(visible, file)
		}
	}
	return visible
}

func decodeVisibleAttachments(raw, root string) ([]MessageAttachment, error) {
	var files []MessageAttachment
	err := json.Unmarshal([]byte(raw), &files)
	return visibleAttachments(files, root), err
}
