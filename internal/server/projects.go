package server

import (
	"context"
	"slices"
	"strings"

	"clara-cloud/ent"
	"clara-cloud/ent/contextoperation"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/run"
	"clara-cloud/ent/sidebargroup"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"entgo.io/ent/dialect"
)

var projectIcons = []string{
	"folder", "coins", "book", "graduation", "pencil", "pen-tool", "code", "terminal",
	"music", "popcorn", "scissors", "palette", "stethoscope", "puzzle", "flower", "briefcase",
	"chart", "medal", "dumbbell", "notebook", "scale", "globe", "plane", "languages",
	"wrench", "paw", "flask", "brain", "heart", "gift",
}

func applyProjectSettings(project ent.SidebarGroup, edit *v1.SidebarGroup) (ent.SidebarGroup, error) {
	project.Title = strings.TrimSpace(edit.Title)
	project.Collapsed = edit.Collapsed
	if edit.Icon != nil {
		project.Icon = edit.GetIcon()
	}
	if edit.Color != nil {
		project.Color = edit.GetColor()
	}
	if edit.Pinned != nil {
		project.Pinned = edit.GetPinned()
	}
	if edit.FolderEntryId != nil {
		id, err := blob.ParseProjectFolderID(edit.GetFolderEntryId())
		if err != nil {
			return project, err
		}
		project.WorkspaceFolderID = id
	}
	if !slices.Contains(projectIcons, project.Icon) ||
		(project.Color != "" && !colorPattern.MatchString(project.Color)) {
		return project, errPreferencesInvalid
	}
	return project, nil
}

func ownedSidebarGroup(ctx context.Context, client *ent.Client, account, id string) (*ent.SidebarGroup, error) {
	return client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account), sidebargroup.IDEQ(id)).Only(ctx)
}

func (s *Server) lockOwnedConversation(ctx context.Context, tx *ent.Tx, account, id string) (*ent.Conversation, error) {
	owned := tx.Conversation.Query().Where(conversation.IDEQ(id), conversation.AccountIDEQ(account))
	if s.Auth.DB.Dialect() == dialect.Postgres {
		owned.ForUpdate()
	}
	return owned.Only(ctx)
}

func conversationIdle(ctx context.Context, tx *ent.Tx, id string) error {
	active, err := tx.Conversation.Query().Where(conversation.IDEQ(id), conversation.Or(
		conversation.HasRunsWith(run.StateIn(run.StateQueued, run.StateRunning, run.StateStopping)),
		conversation.HasContextOperationsWith(contextoperation.StateIn(contextoperation.StateRunning, contextoperation.StateStopping)),
	)).Exist(ctx)
	if err == nil && active {
		return agent.ErrBusy
	}
	return err
}

func (s *Server) rebaseGroupContexts(ctx context.Context, tx *ent.Tx, account, id string, project *ent.SidebarGroup) error {
	groupChats := tx.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.GroupIDEQ(id)).
		Order(ent.Asc(conversation.FieldID))
	if s.Auth.DB.Dialect() == dialect.Postgres {
		groupChats.ForUpdate()
	}
	conversations, err := groupChats.IDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range conversations {
		if err := conversationIdle(ctx, tx, id); err != nil {
			return err
		}
		if err := tx.Conversation.UpdateOneID(id).SetGroupID(project.ID).SetCwd("local:///mnt/space").Exec(ctx); err != nil {
			return err
		}
		if err := s.Agents.RebaseProjectContext(ctx, tx, id, project); err != nil {
			return err
		}
	}
	return nil
}
