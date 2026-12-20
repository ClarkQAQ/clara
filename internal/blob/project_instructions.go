package blob

import (
	"context"
	"path"

	"clara/internal/db/ent"
	"clara/internal/db/ent/sidebargroup"
)

func (kind Scope) virtualTextFile() bool {
	switch kind {
	case Instructions, ResidentInstructions, Memory:
		return true
	}
	return false
}

var EmptyRevision = emptyDigest

// ProjectInstructionsFile resolves the project's folder ID on every operation,
// so moving the folder also moves its instructions.
func ProjectInstructionsFile(ctx context.Context, client *ent.Client, account, projectID string) (string, error) {
	project, err := client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account), sidebargroup.IDEQ(projectID)).Select(sidebargroup.FieldWorkspaceFolderID).Only(ctx)
	if err != nil {
		return "", err
	}
	root, err := ProjectFolder(ctx, client, account, project.WorkspaceFolderID)
	if err != nil {
		return "", err
	}
	return path.Join(root, InstructionsPath), nil
}

type projectInstructionsKey struct{}
type projectInstructionsTarget struct{ id, name string }

// WithProjectInstructions binds the upload to the project and folder resolved
// before staging. An in-flight write must not follow a move or project deletion.
func WithProjectInstructions(ctx context.Context, id, name string) context.Context {
	return context.WithValue(ctx, projectInstructionsKey{}, projectInstructionsTarget{id, name})
}

func checkProjectInstructions(ctx context.Context, client *ent.Client, account string) error {
	target, ok := ctx.Value(projectInstructionsKey{}).(projectInstructionsTarget)
	if !ok {
		return nil
	}
	current, err := ProjectInstructionsFile(ctx, client, account, target.id)
	if err != nil {
		return fileError(err)
	}
	if current != target.name {
		return ErrVersionConflict
	}
	return nil
}
