package server

import (
	"context"
	"strings"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/knowledge"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func composerSkillPath(raw string) (blob.SkillPath, bool) {
	var result blob.SkillPath
	tail, owned := strings.CutPrefix(raw, agentfs.SkillPacksRoot+"/")
	if owned {
		result.PackName, tail, _ = strings.Cut(tail, "/")
		if result.PackName == "" {
			return result, false
		}
	} else {
		id, relative, ok := agentfs.SharedPath(raw)
		if !ok {
			return result, false
		}
		result.ShareID, tail = id, strings.TrimPrefix(relative, "/")
	}
	dir, ok := strings.CutSuffix(tail, "/SKILL.md")
	if !ok || dir == "" || strings.Contains(dir, "/") {
		return result, false
	}
	result.Directory = dir
	return result, true
}

func (s *Server) ResolveComposerReferences(ctx context.Context, req *connect.Request[v1.ResolveComposerReferencesRequest]) (*connect.Response[v1.ResolveComposerReferencesResponse], error) {
	account, err := s.account(ctx, req.Header())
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
		return nil, s.rpcError(ctx, err)
	}
	wiki, err := knowledge.ResolveLibraryReferences(ctx, s.Auth.DB.Client, account.ID, ids)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := &v1.ResolveComposerReferencesResponse{}
	for _, item := range skills {
		result.Skills = append(result.Skills, matchingSkill(item, ""))
	}
	for _, item := range wiki {
		result.Wiki = append(result.Wiki, &v1.ComposerWiki{
			SpaceId: item.SpaceID, PageId: item.PageID, SpaceName: item.SpaceName, Title: item.Title, Description: item.Description,
		})
	}
	return connect.NewResponse(result), nil
}
