package chatapi

import (
	"context"
	"path"

	v1 "clara/internal/rpc/cloud/v1"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/selected/storage/cloud/api"
	"connectrpc.com/connect"
)

func composerSkillPath(raw string) (blob.SkillPath, bool) {
	var result blob.SkillPath
	if path.Base(raw) != "SKILL.md" {
		return result, false
	}
	dir := path.Dir(raw)
	if id, relative, ok := agentfs.SharedPath(dir); ok {
		return blob.SkillPath{ShareID: id, Directory: relative}, true
	}
	if rel, ok := agentfs.StoragePath("", dir); ok {
		return blob.SkillPath{Directory: rel}, true
	}
	return result, false
}

func (s ChatAPI) ResolveComposerReferences(ctx context.Context, req *connect.Request[v1.ResolveComposerReferencesRequest]) (*connect.Response[v1.ResolveComposerReferencesResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	var ids []string
	var paths []blob.SkillPath
	seen := make(map[string]bool)
	for _, id := range req.Msg.EntryIds {
		if !seen[id] && blob.ValidFileID(id) {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	for _, raw := range req.Msg.SkillPaths {
		if item, ok := composerSkillPath(raw); ok && !seen[raw] {
			paths = append(paths, item)
			seen[raw] = true
		}
	}
	skills, err := s.Blobs.ResolveSkills(ctx, account.ID, ids, paths)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	wiki, err := s.Knowledge.ResolveLibraryReferences(ctx, s.Auth.DB.Client, account.ID, ids)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := &v1.ResolveComposerReferencesResponse{}
	for _, item := range skills {
		result.Skills = append(result.Skills, storageapi.MatchingSkill(item, ""))
	}
	for _, item := range wiki {
		result.Wiki = append(result.Wiki, &v1.ComposerWiki{
			PageId: item.PageID, Title: item.Title, Description: item.Description,
		})
	}
	return connect.NewResponse(result), nil
}
