package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"clara/internal/agentfs"
	"clara/internal/blob"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

const maxSkillMetadataFileSize = 512 << 10

func (s *Server) ListSkills(ctx context.Context, req *connect.Request[v1.ListSkillsRequest], stream *connect.ServerStream[v1.ListSkillsResponse]) error {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	if req.Msg.Limit != 0 || req.Msg.Query != "" || req.Msg.Cursor != "" {
		return s.rpcError(ctx, s.streamSkillPage(ctx, account.ID, req.Msg, stream.Send))
	}
	err = s.streamSkills(ctx, account.ID, func(skills []*v1.Skill) error {
		return stream.Send(&v1.ListSkillsResponse{Skills: skills})
	})
	return s.rpcError(ctx, err)
}

func (s *Server) streamSkillPage(ctx context.Context, account string, req *v1.ListSkillsRequest, send func(*v1.ListSkillsResponse) error) error {
	query := strings.ToLower(strings.TrimSpace(req.Query))
	remaining := int(req.Limit)
	if remaining < 0 {
		return fs.ErrInvalid
	}
	if remaining == 0 {
		remaining = 20
	}
	key := fmt.Sprintf("%x:", sha256.Sum256([]byte(account+"\x00"+query)))
	var after, last int64
	if req.Cursor != "" {
		value, ok := strings.CutPrefix(req.Cursor, key)
		var err error
		after, err = strconv.ParseInt(value, 10, 64)
		if !ok || err != nil || after <= 0 {
			return fs.ErrInvalid
		}
	}
	// Start with a small window so a slow search can paint its first rows.
	window := min(3, remaining) + 1
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		items, next, err := s.Blobs.SkillCandidates(ctx, account, query, after, window)
		if err != nil {
			return err
		}
		frame := &v1.ListSkillsResponse{}
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			skill := matchingSkill(item, query)
			if skill == nil {
				continue
			}
			if remaining == 0 {
				frame.NextCursor = key + strconv.FormatInt(last, 10)
				break
			}
			frame.Skills = append(frame.Skills, skill)
			remaining--
			last = item.ID
		}
		if len(frame.Skills) > 0 || frame.NextCursor != "" {
			if err := send(frame); err != nil {
				return err
			}
		}
		if next == 0 || frame.NextCursor != "" {
			return ctx.Err()
		}
		after = next
		window = 32
		if len(frame.Skills) > 0 {
			window = min(31, remaining) + 1
		}
	}
}

func matchingSkill(item blob.SkillCandidate, query string) *v1.Skill {
	skill := &v1.Skill{EntryId: item.EntryID, Name: item.Directory, PackName: item.PackName}
	if item.Size <= maxSkillMetadataFileSize {
		readSkillHeader([]byte(item.Header), skill)
	}
	if query != "" && !strings.Contains(strings.ToLower(skill.Name), query) &&
		!strings.Contains(strings.ToLower(skill.Description), query) && !strings.Contains(strings.ToLower(skill.PackName), query) {
		return nil
	}
	root := path.Join(agentfs.SkillPacksRoot, item.PackName)
	if item.ShareID != "" {
		root = path.Join(agentfs.SharedRoot, item.ShareID)
	}
	skill.Path = path.Join(root, item.Directory, "SKILL.md")
	return skill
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
	if info.Size <= maxSkillMetadataFileSize {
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
		skill := &v1.Skill{EntryId: manifest.EntryID, Name: manifest.Name, Path: manifest.Path, PackName: manifest.PackName}
		if manifest.Size <= maxSkillMetadataFileSize {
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
	if !blob.ReadFrontmatter(string(body), blob.SkillHeaderLimit, &header) {
		return
	}
	if name := strings.TrimSpace(header.Name); name != "" && len([]rune(name)) <= 120 {
		skill.Name = name
	}
	description := []rune(strings.Join(strings.Fields(header.Description), " "))
	skill.Description = string(description[:min(len(description), 1024)])
}
