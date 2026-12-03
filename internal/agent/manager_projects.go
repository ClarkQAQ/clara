package agent

import (
	"context"
	"fmt"
	"strings"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/sidebargroup"
)

type manageProject struct {
	Title             *string  `json:"title,omitempty"`
	Icon              *string  `json:"icon,omitempty"`
	Color             *string  `json:"color,omitempty" jsonschema:"Six-digit hex color; use an empty string to clear it."`
	FolderEntryID     *string  `json:"folder_entry_id,omitempty" jsonschema:"ID of a directory in the account workspace returned by stat or mkdir."`
	Pinned            *bool    `json:"pinned,omitempty"`
	Collapsed         *bool    `json:"collapsed,omitempty"`
	KnowledgeSpaceIDs []string `json:"knowledge_space_ids,omitempty" jsonschema:"Up to 10 reference spaces; use an empty array to clear them."`
}

type managedProjectChange struct {
	Project ProjectView `json:"project"`
	Version int64       `json:"version"`
}

type managedProjectInstructions struct {
	Instructions string `json:"instructions"`
	Revision     string `json:"revision"`
}

func (s *Service) manageProjectSidebar(ctx context.Context, j job, call string, in manageInput) (any, error) {
	var projectID string
	if in.ProjectID != nil {
		projectID = *in.ProjectID
	}
	switch in.Action {
	case "list_projects":
		var sidebar ProjectSidebar
		err := s.DB.Read(ctx, func(tx *ent.Tx) error {
			var err error
			sidebar, err = ReadProjectSidebar(ctx, tx.Client(), j.account)
			return err
		})
		return sidebar, err
	case "create_project", "update_project":
		creating := in.Action == "create_project"
		if in.Project == nil || (creating && (in.ProjectID != nil || in.Project.Title == nil)) || (!creating && projectID == "") {
			return nil, ErrInvalid
		}
		edit := in.Project
		patch := ProjectPatch{
			Title: edit.Title, Icon: edit.Icon, Color: edit.Color, FolderEntryID: edit.FolderEntryID,
			Pinned: edit.Pinned, Collapsed: edit.Collapsed, KnowledgeSpaceIDs: edit.KnowledgeSpaceIDs,
		}
		if creating {
			patch.AutoFolder = edit.FolderEntryID == nil
			patch.CreateKey = (dispatchSource{Run: j.turn, Call: call}).ID()
		}
		sidebar, project, err := s.PutProject(ctx, j.account, projectID, in.SidebarVersion, patch)
		return managedProjectChange{Project: project, Version: sidebar.Version}, err
	case "delete_project":
		if projectID == "" {
			return nil, ErrInvalid
		}
		return s.DeleteProject(ctx, j.account, projectID, in.SidebarVersion)
	case "get_project_instructions", "set_project_instructions":
		return s.manageProjectInstructions(ctx, j.account, projectID, in)
	case "move":
		if in.ID == "" || in.ProjectID == nil {
			return nil, ErrInvalid
		}
		if len(in.ConversationIDs) != 0 && in.SidebarVersion == nil {
			return nil, fmt.Errorf("%w: Provide sidebar_version from the latest project list", ErrInvalid)
		}
		return s.MoveProjectConversation(ctx, j.account, in.ID, projectID, in.SidebarVersion, SidebarOrder{
			ConversationIDs: in.ConversationIDs, FromAgent: true,
		})
	case "reorder_sidebar":
		if in.SidebarVersion == nil {
			return nil, fmt.Errorf("%w: Provide sidebar_version from the latest project list", ErrInvalid)
		}
		return s.ReorderProjectSidebar(ctx, j.account, in.SidebarVersion, SidebarOrder{
			ProjectIDs: in.ProjectIDs, ConversationIDs: in.ConversationIDs, Sort: in.Sort, FromAgent: true,
		})
	default:
		return nil, ErrInvalid
	}
}

func (s *Service) manageProjectInstructions(ctx context.Context, account, projectID string, in manageInput) (managedProjectInstructions, error) {
	var result managedProjectInstructions
	if projectID == "" {
		return result, ErrInvalid
	}
	if _, err := s.DB.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account), sidebargroup.IDEQ(projectID)).OnlyID(ctx); err != nil {
		return result, err
	}
	store := s.Blobs.Scope(blob.ProjectInstructions)
	name := blob.ProjectInstructionsFile(projectID)
	if in.Action == "get_project_instructions" {
		body, revision, err := store.ReadVersion(ctx, account, name)
		return managedProjectInstructions{Instructions: string(body), Revision: revision}, err
	}
	if in.Instructions == nil || in.Revision == "" {
		return result, fmt.Errorf("%w: Provide instructions and the current revision", ErrInvalid)
	}
	revision, err := store.WriteStream(ctx, account, name, strings.NewReader(*in.Instructions), 0600, false, true, in.Revision)
	return managedProjectInstructions{Instructions: *in.Instructions, Revision: revision}, err
}
