package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"clara/internal/agentfs"
	"clara/internal/apperror"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/sidebargroup"
	"clara/internal/db/ent/sidebarversion"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"entgo.io/ent/dialect"
)

var (
	ErrSidebarConflict        = apperror.New("sidebar_changed", "Settings changed on another device. Reload and try again.")
	ErrProjectSettingsInvalid = fmt.Errorf("Invalid settings format or value: %w", ErrInvalid)
	projectColorPattern       = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

var projectIcons = []string{
	"folder", "coins", "book", "graduation", "pencil", "pen-tool", "code", "terminal",
	"music", "popcorn", "scissors", "palette", "stethoscope", "puzzle", "flower", "briefcase",
	"chart", "medal", "dumbbell", "notebook", "scale", "globe", "plane", "languages",
	"wrench", "paw", "flask", "brain", "heart", "gift",
}

type ProjectSidebar struct {
	Version  int64         `json:"version"`
	Projects []ProjectView `json:"projects"`
}

type ProjectView struct {
	ID                string   `json:"id"`
	Title             string   `json:"title"`
	Icon              string   `json:"icon"`
	Color             string   `json:"color"`
	FolderEntryID     string   `json:"folder_entry_id,omitempty"`
	FolderPath        string   `json:"folder_path,omitempty"`
	Pinned            bool     `json:"pinned"`
	Collapsed         bool     `json:"collapsed"`
	KnowledgeSpaceIDs []string `json:"knowledge_space_ids"`
}

type ProjectPatch struct {
	Title, Icon, Color, FolderEntryID *string
	Pinned, Collapsed                 *bool
	KnowledgeSpaceIDs                 []string
	AutoFolder                        bool
	CreateKey                         string
}

func ReadProjectSidebar(ctx context.Context, client *ent.Client, account string) (ProjectSidebar, error) {
	version, err := client.SidebarVersion.Query().Where(sidebarversion.AccountIDEQ(account)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return ProjectSidebar{}, err
	}
	rows, err := client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account)).
		Order(ent.Asc(sidebargroup.FieldPosition, sidebargroup.FieldID)).All(ctx)
	if err != nil {
		return ProjectSidebar{}, err
	}
	result := ProjectSidebar{Projects: make([]ProjectView, 0, len(rows))}
	if version != nil {
		result.Version = version.Version
	}
	for _, row := range rows {
		project := ProjectView{ID: row.ID, Title: row.Title, Icon: row.Icon, Color: row.Color,
			Pinned: row.Pinned, Collapsed: row.Collapsed}
		if row.WorkspaceFolderID != 0 {
			folder, err := blob.ProjectFolder(ctx, client, account, row.WorkspaceFolderID)
			if err != nil && !errors.Is(err, blob.ErrProjectFolderRequired) {
				return ProjectSidebar{}, err
			}
			if folder != "" {
				project.FolderEntryID, err = blob.PublicFileID(ctx, client, row.WorkspaceFolderID)
				if err != nil {
					return ProjectSidebar{}, err
				}
				project.FolderPath = folder
			}
		}
		refs, err := ProjectKnowledgeReferences(row)
		if err != nil {
			return ProjectSidebar{}, err
		}
		project.KnowledgeSpaceIDs = make([]string, 0, len(refs))
		for _, ref := range refs {
			project.KnowledgeSpaceIDs = append(project.KnowledgeSpaceIDs, ref.SpaceID)
		}
		result.Projects = append(result.Projects, project)
	}
	return result, nil
}

func (s *Service) changeProjectSidebar(ctx context.Context, account string, version *int64, createIDs []string, change func(*ent.Tx) error) (ProjectSidebar, error) {
	var result ProjectSidebar
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if len(createIDs) != 0 {
			exists, err := tx.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account), sidebargroup.IDIn(createIDs...)).Exist(ctx)
			if err != nil {
				return err
			}
			if exists {
				result, err = ReadProjectSidebar(ctx, tx.Client(), account)
				return err
			}
		}
		if err := tx.SidebarVersion.Create().SetAccountID(account).
			OnConflictColumns(sidebarversion.FieldAccountID).Ignore().Exec(ctx); err != nil {
			return err
		}
		update := tx.SidebarVersion.Update().Where(sidebarversion.AccountIDEQ(account))
		if version != nil {
			update.Where(sidebarversion.VersionEQ(*version))
		}
		count, err := update.AddVersion(1).Save(ctx)
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrSidebarConflict
		}
		if err := change(tx); err != nil {
			return err
		}
		s.DB.NotifyAccountActivityAfterCommit(tx, account)
		result, err = ReadProjectSidebar(ctx, tx.Client(), account)
		return err
	})
	if err != nil {
		return ProjectSidebar{}, err
	}
	return result, nil
}

func projectByID(ctx context.Context, tx *ent.Tx, account, projectID string) (*ent.SidebarGroup, error) {
	return tx.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account), sidebargroup.IDEQ(projectID)).Only(ctx)
}

func (s *Service) PutProject(ctx context.Context, account, projectID string, version *int64, patch ProjectPatch) (ProjectSidebar, ProjectView, error) {
	creating := projectID == ""
	if (creating && patch.Title == nil) || (!creating && (patch.AutoFolder || patch.CreateKey != "")) {
		return ProjectSidebar{}, ProjectView{}, ErrProjectSettingsInvalid
	}
	if patch.Title != nil && (strings.TrimSpace(*patch.Title) == "" || utf8.RuneCountInString(*patch.Title) > 80) {
		return ProjectSidebar{}, ProjectView{}, ErrProjectSettingsInvalid
	}
	var createIDs []string
	if creating {
		if patch.CreateKey != "" {
			legacyID := fmt.Sprintf("group_%x", sha256.Sum256([]byte(account+"\x00"+patch.CreateKey)))
			projectID = id.Derive("group", "sidebar.project", legacyID)
			createIDs = []string{legacyID, projectID}
		} else {
			projectID = id.New("group")
		}
	}
	result, err := s.changeProjectSidebar(ctx, account, version, createIDs, func(tx *ent.Tx) error {
		project := &ent.SidebarGroup{ID: projectID, AccountID: account, Icon: "folder"}
		if !creating {
			var err error
			project, err = projectByID(ctx, tx, account, projectID)
			if err != nil {
				return err
			}
		}
		previous := *project
		if err := s.applyProjectPatch(ctx, tx, project, patch, creating); err != nil {
			return err
		}
		if creating {
			entstore.MarkChangeAfterCommit(ctx, tx)
			return insertProject(ctx, tx, project)
		}
		if project.WorkspaceFolderID != previous.WorkspaceFolderID {
			if err := s.rebaseProjectConversations(ctx, tx, account, projectID, project); err != nil {
				return err
			}
		}
		if entstore.TrackingCommittedChanges(ctx) {
			before, beforeErr := ProjectKnowledgeReferences(&previous)
			after, afterErr := ProjectKnowledgeReferences(project)
			if previous.Title != project.Title || previous.Icon != project.Icon || previous.Color != project.Color ||
				previous.Pinned != project.Pinned || previous.Collapsed != project.Collapsed ||
				previous.WorkspaceFolderID != project.WorkspaceFolderID || beforeErr != nil || afterErr != nil || !slices.Equal(before, after) {
				entstore.MarkChangeAfterCommit(ctx, tx)
			}
		}
		return tx.SidebarGroup.UpdateOneID(projectID).SetTitle(project.Title).SetCollapsed(project.Collapsed).
			SetIcon(project.Icon).SetColor(project.Color).SetPinned(project.Pinned).SetWorkspaceFolderID(project.WorkspaceFolderID).
			SetKnowledgeReferences(project.KnowledgeReferences).Exec(ctx)
	})
	if err != nil {
		return ProjectSidebar{}, ProjectView{}, err
	}
	if len(createIDs) == 0 {
		createIDs = []string{projectID}
	}
	for _, key := range createIDs {
		for _, project := range result.Projects {
			if project.ID == key {
				return result, project, nil
			}
		}
	}
	return ProjectSidebar{}, ProjectView{}, &ent.NotFoundError{}
}

func (s *Service) applyProjectPatch(ctx context.Context, tx *ent.Tx, project *ent.SidebarGroup, patch ProjectPatch, creating bool) error {
	if patch.Title != nil {
		project.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.Icon != nil {
		project.Icon = *patch.Icon
	}
	if patch.Color != nil {
		project.Color = *patch.Color
	}
	if patch.Pinned != nil {
		project.Pinned = *patch.Pinned
	}
	if patch.Collapsed != nil {
		project.Collapsed = *patch.Collapsed
	}
	if !slices.Contains(projectIcons, project.Icon) || (project.Color != "" && !projectColorPattern.MatchString(project.Color)) {
		return ErrProjectSettingsInvalid
	}
	if patch.KnowledgeSpaceIDs != nil {
		if len(patch.KnowledgeSpaceIDs) > maxKnowledgeReferences {
			return ErrProjectSettingsInvalid
		}
		refs := make([]KnowledgeReference, 0, len(patch.KnowledgeSpaceIDs))
		for _, space := range patch.KnowledgeSpaceIDs {
			refs = append(refs, KnowledgeReference{SpaceID: space})
		}
		if err := s.ValidateKnowledgeReferences(ctx, tx.Client(), project.AccountID, refs); err != nil {
			return err
		}
		project.KnowledgeReferences = encodeKnowledgeReferences(refs)
	}
	if patch.FolderEntryID != nil {
		folderID, err := blob.ParseProjectFolderID(ctx, tx.Client(), *patch.FolderEntryID)
		if err != nil {
			return err
		}
		project.WorkspaceFolderID = folderID
	} else if patch.AutoFolder {
		if s.Blobs == nil {
			return blob.ErrProjectFolderRequired
		}
		folderID, err := s.Blobs.CreateProjectFolder(ctx, tx, project.AccountID, project.Title)
		if err != nil {
			return err
		}
		project.WorkspaceFolderID = folderID
	}
	if creating || patch.FolderEntryID != nil {
		_, err := blob.ProjectFolder(ctx, tx.Client(), project.AccountID, project.WorkspaceFolderID)
		return err
	}
	return nil
}

func insertProject(ctx context.Context, tx *ent.Tx, project *ent.SidebarGroup) error {
	last, err := tx.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(project.AccountID)).
		Order(ent.Desc(sidebargroup.FieldPosition)).Select(sidebargroup.FieldPosition).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	position := int64(1)
	if last != nil {
		position = last.Position + 1
	}
	return tx.SidebarGroup.Create().SetID(project.ID).SetAccountID(project.AccountID).SetTitle(project.Title).
		SetCollapsed(project.Collapsed).SetIcon(project.Icon).SetColor(project.Color).SetPinned(project.Pinned).
		SetWorkspaceFolderID(project.WorkspaceFolderID).SetKnowledgeReferences(project.KnowledgeReferences).SetPosition(position).Exec(ctx)
}

func (s *Service) DeleteProject(ctx context.Context, account, projectID string, version *int64) (ProjectSidebar, error) {
	if projectID == "" {
		return ProjectSidebar{}, ErrProjectSettingsInvalid
	}
	return s.changeProjectSidebar(ctx, account, version, nil, func(tx *ent.Tx) error {
		if _, err := projectByID(ctx, tx, account, projectID); err != nil {
			return err
		}
		if err := s.rebaseProjectConversations(ctx, tx, account, projectID, &ent.SidebarGroup{}); err != nil {
			return err
		}
		if err := blob.DeleteProjectInstructions(ctx, tx, account, projectID); err != nil {
			return err
		}
		entstore.MarkChangeAfterCommit(ctx, tx)
		return tx.SidebarGroup.DeleteOneID(projectID).Exec(ctx)
	})
}

func (s *Service) MoveProjectConversation(ctx context.Context, account, conversationID, projectID string, version *int64, order SidebarOrder) (ProjectSidebar, error) {
	ids := order.ConversationIDs
	syncSort := order.FromAgent && len(ids) != 0
	if syncSort && version == nil {
		return ProjectSidebar{}, ErrProjectSettingsInvalid
	}
	return s.changeProjectSidebar(ctx, account, version, nil, func(tx *ent.Tx) error {
		if syncSort {
			if err := validateProjectSidebarOrder(ctx, tx, account, SidebarOrder{ConversationIDs: ids}); err != nil {
				return err
			}
		}
		project := &ent.SidebarGroup{}
		if projectID != "" {
			var err error
			project, err = projectByID(ctx, tx, account, projectID)
			if err != nil {
				return err
			}
		}
		query := sidebarConversations(tx, account).Where(conversation.IDEQ(conversationID))
		if s.DB.Dialect() == dialect.Postgres {
			query.ForUpdate()
		}
		chat, err := query.Only(ctx)
		if err != nil {
			return err
		}
		if chat.GroupID != project.ID {
			if chat.Locked {
				return ErrLocked
			}
			if err := ensureIdle(ctx, tx, chat.ID); err != nil {
				return err
			}
			first, err := tx.Conversation.Query().Where(conversation.AccountIDEQ(account)).
				Order(ent.Asc(conversation.FieldManualOrder)).Select(conversation.FieldManualOrder).First(ctx)
			if err != nil {
				return err
			}
			if err := tx.Conversation.UpdateOneID(chat.ID).SetGroupID(project.ID).SetCwd(agentfs.DefaultCwd).
				SetManualOrder(first.ManualOrder - 1).Exec(ctx); err != nil {
				return err
			}
			if err := s.RebaseProjectContext(ctx, tx, chat.ID, project); err != nil {
				return err
			}
			entstore.MarkChangeAfterCommit(ctx, tx)
		}
		if len(ids) != 0 && !slices.Contains(ids, chat.ID) {
			return ErrProjectSettingsInvalid
		}
		if err := setProjectSidebarConversationPositions(ctx, tx, account, ids); err != nil {
			return err
		}
		if syncSort {
			return setProjectSidebarSort(ctx, tx, account, "manual", true)
		}
		return nil
	})
}

func (s *Service) rebaseProjectConversations(ctx context.Context, tx *ent.Tx, account, projectID string, target *ent.SidebarGroup) error {
	query := tx.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.GroupIDEQ(projectID)).
		Order(ent.Asc(conversation.FieldID))
	if s.DB.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	ids, err := query.IDs(ctx)
	if err != nil {
		return err
	}
	for _, chat := range ids {
		if err := ensureIdle(ctx, tx, chat); err != nil {
			return err
		}
		if err := tx.Conversation.UpdateOneID(chat).SetGroupID(target.ID).SetCwd(agentfs.DefaultCwd).Exec(ctx); err != nil {
			return err
		}
		if err := s.RebaseProjectContext(ctx, tx, chat, target); err != nil {
			return err
		}
	}
	return nil
}
