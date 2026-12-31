package turn

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/sidebargroup"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
)

type Project struct {
	*ent.SidebarGroup
	Root string
}

func ReadProject(ctx context.Context, client *ent.Client, account, project string) (*Project, error) {
	if project == "" {
		return &Project{SidebarGroup: &ent.SidebarGroup{}}, nil
	}
	group, err := client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account), sidebargroup.IDEQ(project)).Only(ctx)
	if err != nil {
		return nil, err
	}
	root, err := blob.ProjectFolder(ctx, client, account, group.WorkspaceFolderID)
	if err != nil {
		return nil, err
	}
	return &Project{SidebarGroup: group, Root: root}, nil
}

func WorkspaceRoot(project *Project) string {
	if project != nil {
		return project.Root
	}
	return ""
}

func (j Job) PersonalizationAllowed() bool {
	return !j.Temporary || j.TemporaryPersonalization == nil || *j.TemporaryPersonalization
}

func (j Job) ImportantMemoryAllowed() bool {
	return !j.Temporary || (j.TemporaryPersonalization != nil && *j.TemporaryPersonalization)
}

func (j Job) WorkspaceOptions() agentfs.WorkspaceOptions {
	options := agentfs.WorkspaceOptions{HideMemory: j.Temporary, HideAccountInstructions: !j.PersonalizationAllowed(),
		ResidentInstructions: j.Kind == "clara", ShowHomeGreetings: j.Kind == "clara"}
	if j.Project != nil {
		options.ProjectID = j.Project.ID
	}
	return options
}
