package agentfs

import (
	"context"
	"path"

	"clara/internal/selected/storage/cloud"
)

func SkillPath(skill blob.SkillCandidate) string {
	if skill.ShareID != "" {
		return path.Join(SharedRoot, skill.ShareID, skill.Location, "SKILL.md")
	}
	return path.Join(MountRoot, skill.Location, "SKILL.md")
}

// SkillPreview uses one search page per scope. Its cursor is valid in the search tool.
func (n Namespace) SkillPreview(ctx context.Context, root string) (blob.SearchPage, error) {
	return n.search(ctx, root, "", "skill", "", 100)
}
