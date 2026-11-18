package blob

import (
	"context"
	"io/fs"
	"strings"
	"time"

	"clara-cloud/ent"
	storedblob "clara-cloud/ent/blob"
	"clara-cloud/ent/specialfile"
)

func (kind Scope) virtualTextFile() bool {
	return kind == Instructions || kind == Memory || kind == ProjectInstructions
}

func ProjectInstructionsFile(project string) string {
	return "/" + project + InstructionsPath
}

func validProjectInstructionsFile(name string) bool {
	project, ok := strings.CutSuffix(strings.TrimPrefix(name, "/"), InstructionsPath)
	return ok && project != "" && !strings.Contains(project, "/")
}

// DeleteProjectInstructions deletes a project's rules within the caller's transaction.
func DeleteProjectInstructions(ctx context.Context, tx *ent.Tx, account, project string) error {
	name := ProjectInstructionsFile(project)
	if !validProjectInstructionsFile(name) {
		return fs.ErrInvalid
	}
	filters := specialfile.And(specialfile.AccountIDEQ(account), specialfile.KindEQ(string(ProjectInstructions)), filePath(name))
	if _, err := tx.Blob.Update().Where(storedblob.HasSpecialFilesWith(filters)).
		SetTouchedAt(time.Now().UnixMilli()).Save(ctx); err != nil {
		return err
	}
	_, err := tx.SpecialFile.Delete().Where(filters).Exec(ctx)
	return err
}
