package blob

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"clara/internal/db/ent"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/sidebargroup"
)

func (kind Scope) virtualTextFile() bool {
	switch kind {
	case Instructions, ResidentInstructions, Memory, ProjectInstructions:
		return true
	default:
		return false
	}
}

func ProjectInstructionsFile(project string) string {
	return "/" + project + InstructionsPath
}

func validProjectInstructionsFile(name string) bool {
	return projectInstructionsID(name) != ""
}

func projectInstructionsID(name string) string {
	relative, absolute := strings.CutPrefix(name, "/")
	project, ok := strings.CutSuffix(relative, InstructionsPath)
	if !absolute || !ok || project == "." || project == ".." || strings.Contains(project, "/") {
		return ""
	}
	return project
}

func requireProjectInstructions(ctx context.Context, client *ent.Client, account, name string) error {
	project := projectInstructionsID(name)
	if project == "" {
		return fs.ErrInvalid
	}
	exists, err := client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account), sidebargroup.IDEQ(project)).Exist(ctx)
	if err != nil {
		return err
	}
	if !exists {
		// A bare fs.ErrNotExist means an existing project has empty virtual rules.
		return fmt.Errorf("Project does not exist: %w", fs.ErrNotExist)
	}
	return nil
}

// DeleteProjectInstructions deletes a project's rules within the caller's transaction.
func DeleteProjectInstructions(ctx context.Context, tx *ent.Tx, account, project string) error {
	name := ProjectInstructionsFile(project)
	if err := requireProjectInstructions(ctx, tx.Client(), account, name); err != nil {
		return err
	}
	filters := file.And(file.AccountIDEQ(account), file.KindEQ(string(ProjectInstructions)), filePath(name))
	if _, err := tx.Blob.Update().Where(storedblob.HasFilesWith(filters)).
		SetTouchedAt(time.Now().UnixMilli()).Save(ctx); err != nil {
		return err
	}
	_, err := tx.File.Delete().Where(filters).Exec(ctx)
	return err
}
