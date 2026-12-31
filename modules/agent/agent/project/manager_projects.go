package project

import (
	"context"
	"fmt"

	ent "clara/ent/cloud"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/projects"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/chat/cloud/workspace"
	"clara/pkg/tool"
)

type ManagedProjectChange struct {
	Project projects.ProjectView `json:"project"`
	Version int64                `json:"version"`
}

func (s *Service) manage(ctx context.Context, j turnstate.Job, call, op string, in Input) (any, error) {
	var projectID string
	if in.ProjectID != nil {
		projectID = *in.ProjectID
	}
	switch op {
	case "list":
		var sidebar projects.ProjectSidebar
		err := s.DB.Read(ctx, func(tx *ent.Tx) error {
			var err error
			sidebar, err = projects.ReadSidebar(ctx, tx.Client(), j.Account)
			return err
		})
		return sidebar, err
	case "make", "configure":
		creating := op == "make"
		if in.Project == nil || (creating && (in.ProjectID != nil || in.Project.Title == nil)) || (!creating && projectID == "") {
			return nil, host.ErrInvalid
		}
		edit := in.Project
		patch := projects.ProjectPatch{
			Title: edit.Title, Icon: edit.Icon, Color: edit.Color, FolderEntryID: edit.FolderEntryID,
			Pinned: edit.Pinned, Collapsed: edit.Collapsed,
		}
		if creating {
			patch.AutoFolder = edit.FolderEntryID == nil
			patch.CreateKey = (chats.DispatchSource{Run: j.Turn, Call: call}).ID()
		}
		sidebar, project, err := s.Projects.Put(ctx, j.Account, projectID, in.SidebarVersion, patch)
		return ManagedProjectChange{Project: project, Version: sidebar.Version}, err
	case "remove":
		if projectID == "" {
			return nil, host.ErrInvalid
		}
		return s.Projects.Delete(ctx, j.Account, projectID, in.SidebarVersion)
	case "move":
		if in.ID == "" {
			//nolint:staticcheck // The model receives this instruction verbatim.
			return nil, fmt.Errorf("Provide the target session id.")
		}
		if in.ProjectID == nil {
			return nil, host.ErrInvalid
		}
		if len(in.ConversationIDs) != 0 && in.SidebarVersion == nil {
			return nil, fmt.Errorf("%w: Provide sidebar_version from the latest project list", host.ErrInvalid)
		}
		return s.Projects.MoveConversation(ctx, j.Account, in.ID, projectID, in.SidebarVersion, projects.SidebarOrder{
			ConversationIDs: in.ConversationIDs, FromAgent: true,
		})
	case "reorder":
		if in.SidebarVersion == nil {
			return nil, fmt.Errorf("%w: Provide sidebar_version from the latest project list", host.ErrInvalid)
		}
		return s.Projects.ReorderSidebar(ctx, j.Account, in.SidebarVersion, projects.SidebarOrder{
			ProjectIDs: in.ProjectIDs, ConversationIDs: in.ConversationIDs, Sort: in.Sort, FromAgent: true,
		})
	default:
		return nil, host.ErrInvalid
	}
}

func (s *Service) Tools(j turnstate.Job) []tool.Tool {
	return Tools(projects.ProjectIcons, tool.ResultSchema[projects.ProjectSidebar](), tool.ResultSchema[ManagedProjectChange](), func(ctx context.Context, op string, in Input, call string) (tool.Result, error) {
		if err := workspace.AuthorizeManagement(ctx, s.DB.Client, j); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		result, err := s.manage(ctx, j, call, op, in)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.JSONResult(result)
	})
}
