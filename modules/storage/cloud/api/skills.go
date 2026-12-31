package storageapi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	v1 "clara/internal/rpc/cloud/v1"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"connectrpc.com/connect"
)

func (s StorageAPI) ListSkills(ctx context.Context, req *connect.Request[v1.ListSkillsRequest], stream *connect.ServerStream[v1.ListSkillsResponse]) error {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return err
	}
	if req.Msg.Limit != 0 || req.Msg.Query != "" || req.Msg.Cursor != "" {
		return s.RPCError(ctx, s.StreamSkillPage(ctx, account.ID, req.Msg, stream.Send))
	}
	err = s.StreamSkills(ctx, account.ID, func(skills []*v1.Skill) error {
		return stream.Send(&v1.ListSkillsResponse{Skills: skills})
	})
	return s.RPCError(ctx, err)
}

func (s StorageAPI) StreamSkillPage(ctx context.Context, account string, req *v1.ListSkillsRequest, send func(*v1.ListSkillsResponse) error) error {
	query := strings.ToLower(strings.TrimSpace(req.Query))
	remaining := int(req.Limit)
	if remaining < 0 {
		return fs.ErrInvalid
	}
	remaining = cmp.Or(remaining, 20)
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
			skill := MatchingSkill(item, query)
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

func MatchingSkill(item blob.SkillCandidate, query string) *v1.Skill {
	if query != "" {
		match := func(value string) bool { return strings.Contains(strings.ToLower(value), query) }
		if !match(item.Name) && !match(item.Title) && !match(item.Description) &&
			!match(item.Directory) && !match(item.SharedName) && !match(item.Location) && !slices.ContainsFunc(item.Tags, match) {
			return nil
		}
	}
	return &v1.Skill{EntryId: item.EntryID, Name: item.Name, Description: item.Description, Path: agentfs.SkillPath(item)}
}

func (s StorageAPI) StreamSkills(ctx context.Context, account string, emit func([]*v1.Skill) error) error {
	var after int64
	for {
		items, next, err := s.Blobs.SkillCandidates(ctx, account, "", after, 32)
		if err != nil {
			return err
		}
		if len(items) != 0 {
			batch := make([]*v1.Skill, len(items))
			for i, item := range items {
				batch[i] = MatchingSkill(item, "")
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
