package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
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
	if query != "" {
		match := func(value string) bool { return strings.Contains(strings.ToLower(value), query) }
		if !match(item.Name) && !match(item.Title) && !match(item.Description) &&
			!match(item.Directory) && !match(item.PackName) && !slices.ContainsFunc(item.Tags, match) {
			return nil
		}
	}
	root := path.Join(agentfs.SkillPacksRoot, item.PackName)
	if item.ShareID != "" {
		root = path.Join(agentfs.SharedRoot, item.ShareID)
	}
	return &v1.Skill{EntryId: item.EntryID, Name: item.Name, Description: item.Description,
		PackName: item.PackName, Path: path.Join(root, item.Directory, "SKILL.md")}
}

type managedSkill struct {
	Name        string   `json:"name"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description"`
	Tags        []string `json:"tags,omitempty"`
	ID          string   `json:"id"`
	EntryID     string   `json:"entryId"`
	Path        string   `json:"path"`
	Size        int64    `json:"size"`
	ModifiedAt  int64    `json:"modifiedAt"`
	Valid       bool     `json:"valid"`
}

func (s *Server) managedSkills(ctx context.Context, actor, root string, entries []blob.Entry) ([]managedSkill, error) {
	ids := make([]string, len(entries))
	for i, entry := range entries {
		ids[i] = entry.ID
	}
	items, err := s.Blobs.ResolveSkills(ctx, actor, ids, nil)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]blob.SkillCandidate, len(items))
	for _, item := range items {
		byID[item.EntryID] = item
	}
	skills := make([]managedSkill, len(entries))
	for i, entry := range entries {
		id := path.Base(entry.Path)
		item, valid := byID[entry.ID]
		skill := managedSkill{ID: id, EntryID: entry.ID, Path: root + entry.Path, Valid: valid,
			Size: entry.Size, ModifiedAt: entry.Modified.UnixMilli(), Name: id}
		if valid {
			skill.Name, skill.Title = item.Name, item.Title
			skill.Description, skill.Tags = item.Description, item.Tags
			skill.Path += "/SKILL.md"
			skill.Size = item.Size
			skill.ModifiedAt = max(skill.ModifiedAt, item.ModifiedAt)
		}
		skills[i] = skill
	}
	return skills, nil
}

func (s *Server) streamSkills(ctx context.Context, account string, emit func([]*v1.Skill) error) error {
	var after int64
	for {
		items, next, err := s.Blobs.SkillCandidates(ctx, account, "", after, 32)
		if err != nil {
			return err
		}
		if len(items) != 0 {
			batch := make([]*v1.Skill, len(items))
			for i, item := range items {
				batch[i] = matchingSkill(item, "")
			}
			if err := emit(batch); err != nil {
				return err
			}
		}
		if next == 0 || ctx.Err() != nil {
			return ctx.Err()
		}
		after = next
	}
}
