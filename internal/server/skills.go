package server

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"

	"clara/internal/agentfs"
	"clara/internal/blob"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) ListSkills(ctx context.Context, req *connect.Request[v1.ListSkillsRequest], stream *connect.ServerStream[v1.ListSkillsResponse]) error {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	err = s.streamSkills(ctx, account.ID, func(skills []*v1.Skill) error {
		return stream.Send(&v1.ListSkillsResponse{Skills: skills})
	})
	return s.rpcError(ctx, err)
}

type managedSkill struct {
	ID          string `json:"id"`
	EntryID     string `json:"entryId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	ModifiedAt  int64  `json:"modifiedAt"`
	Valid       bool   `json:"valid"`
}

func summarizeSkill(item blob.Entry, root string, stat func(string) (blob.Entry, error), read func(string) ([]byte, error)) (managedSkill, error) {
	id := path.Base(item.Path)
	result := managedSkill{ID: id, Name: id, Path: root + item.Path,
		Size: item.Size, ModifiedAt: item.Modified.UnixMilli()}
	if !item.Mode.IsDir() {
		return result, nil
	}
	manifest := item.Path + "/SKILL.md"
	info, err := stat(manifest)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode.IsDir() {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	result.Path = root + manifest
	result.Valid = true
	result.Size = info.Size
	result.ModifiedAt = max(result.ModifiedAt, info.Modified.UnixMilli())
	if info.Size <= 512<<10 {
		body, err := read(manifest)
		if errors.Is(err, fs.ErrNotExist) {
			result.Valid = false
			return result, nil
		}
		if err != nil {
			return result, err
		}
		metadata := &v1.Skill{Name: id}
		readSkillHeader(body, metadata)
		result.Name, result.Description = metadata.Name, metadata.Description
	}
	return result, nil
}

func (s *Server) streamSkills(ctx context.Context, account string, emit func([]*v1.Skill) error) error {
	workspace := agentfs.Namespace{Store: s.Blobs, Account: account}
	batch := make([]*v1.Skill, 0, 32)
	if err := agentfs.DiscoverSkills(ctx, s.Blobs, account, func(manifest agentfs.SkillManifest) error {
		skill := &v1.Skill{Name: manifest.Name, Path: manifest.Path, PackName: manifest.PackName}
		if manifest.Size <= 512<<10 {
			body, err := workspace.Read(ctx, manifest.Path)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, blob.ErrVersionConflict) {
				return nil
			}
			if err != nil {
				return err
			}
			readSkillHeader(body, skill)
		}
		batch = append(batch, skill)
		if len(batch) < cap(batch) {
			return nil
		}
		err := emit(batch)
		batch = make([]*v1.Skill, 0, 32)
		return err
	}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(batch) > 0 {
		return emit(batch)
	}
	return nil
}

func readSkillHeader(body []byte, skill *v1.Skill) {
	var header struct{ Name, Description string }
	if !blob.ReadFrontmatter(string(body), 8192, &header) {
		return
	}
	if name := strings.TrimSpace(header.Name); name != "" && len([]rune(name)) <= 120 {
		skill.Name = name
	}
	description := []rune(strings.Join(strings.Fields(header.Description), " "))
	skill.Description = string(description[:min(len(description), 1024)])
}
