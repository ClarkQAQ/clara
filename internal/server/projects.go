package server

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"unicode/utf8"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/db/query"
	v1 "clara-cloud/internal/rpc/clara/v1"
)

var projectIcons = []string{
	"folder", "coins", "book", "graduation", "pencil", "pen-tool", "code", "terminal",
	"music", "popcorn", "scissors", "palette", "stethoscope", "puzzle", "flower", "briefcase",
	"chart", "medal", "dumbbell", "notebook", "scale", "globe", "plane", "languages",
	"wrench", "paw", "flask", "brain", "heart", "gift",
}

func applyProjectSettings(project query.SidebarGroup, edit *v1.SidebarGroup) (query.SidebarGroup, error) {
	project.Title = strings.TrimSpace(edit.Title)
	project.Collapsed = booleanInteger(edit.Collapsed)
	if edit.Icon != nil {
		project.Icon = edit.GetIcon()
	}
	if edit.Color != nil {
		project.Color = edit.GetColor()
	}
	if edit.MemoryMode != nil {
		if edit.Id != "" && edit.GetMemoryMode() != project.MemoryMode {
			return project, errPreferencesInvalid
		}
		project.MemoryMode = edit.GetMemoryMode()
	}
	if edit.Instructions != nil {
		project.Instructions = strings.TrimSpace(edit.GetInstructions())
	}
	if edit.Pinned != nil {
		project.Pinned = booleanInteger(edit.GetPinned())
	}
	if edit.WorkspaceAccess != nil {
		project.WorkspaceAccess = booleanInteger(edit.GetWorkspaceAccess())
	}
	if !slices.Contains(projectIcons, project.Icon) ||
		(project.Color != "" && !colorPattern.MatchString(project.Color)) ||
		(project.MemoryMode != "default" && project.MemoryMode != "project") ||
		utf8.RuneCountInString(project.Instructions) > 12000 {
		return project, errPreferencesInvalid
	}
	return project, nil
}

func booleanInteger(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func rebaseGroupContexts(ctx context.Context, tx *sql.Tx, q *query.Queries, account, id string, project query.SidebarGroup) error {
	conversations, err := q.SidebarGroupConversationIDs(ctx, query.SidebarGroupConversationIDsParams{AccountID: account, GroupID: id})
	if err != nil {
		return err
	}
	for _, conversation := range conversations {
		if err := agent.RebaseProjectContext(ctx, tx, conversation, project); err != nil {
			return err
		}
	}
	return nil
}
