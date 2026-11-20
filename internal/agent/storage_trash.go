package agent

import (
	"context"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/knowledge"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

const wikiTrashKind = "wiki"
const fileTrashKind = "file"

type storageTrashItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	DeletedAt int64  `json:"deleted_at"`
}

type storageTrashPage struct {
	Items      []storageTrashItem `json:"items"`
	NextCursor string             `json:"next_cursor,omitempty"`
}

func (s *Service) listStorageTrashTool(j job) tool.Tool {
	type input struct {
		Path   string `json:"path,omitempty" description:"Use local:///mnt/space for files or local:///mnt/wiki for knowledge. Defaults to the account workspace."`
		Cursor string `json:"cursor,omitempty" description:"The next_cursor for the same trash location."`
	}
	return tool.Func(tool.Definition{Name: "list_trash", Description: "List entries that can be restored from account storage trash.",
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}, func(ctx context.Context, in input) (tool.Result, error) {
		if in.Path == "" && workspaceRoot(j.project) == "" {
			in.Path = agentfs.SpaceRoot
		} else if in.Path == "" {
			in.Path = agentfs.WikiRoot
		}
		target, err := agentfs.ResolveWorkspace(in.Path, agentfs.DefaultCwd, workspaceRoot(j.project))
		if err != nil || target.Scheme != "local" {
			return tool.ErrorResult(fs.ErrInvalid.Error()), nil
		}
		page, err := s.storageTrash(ctx, j, target.Path, in.Cursor)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return resultJSON(page)
	})
}

func (s *Service) storageTrash(ctx context.Context, j job, path, cursor string) (storageTrashPage, error) {
	const limit = 12
	page := storageTrashPage{Items: []storageTrashItem{}}
	switch path {
	case agentfs.WikiRoot:
		if s.Knowledge == nil {
			return page, fs.ErrNotExist
		}
		result, err := s.Knowledge.BrowseTrash(ctx, j.account, cursor, limit)
		if err != nil {
			return page, err
		}
		for _, row := range result.Items {
			item := storageTrashItem{ID: fmt.Sprintf("%s:%s:%s:%d", wikiTrashKind, row.SpaceID, row.PageID, row.MetadataRevision),
				Kind: "directory", Name: row.Name, DeletedAt: row.DeletedAt}
			agentfs.ObserveAccess(ctx, agentfs.Access{Path: row.SpaceID, ID: row.PageID, Trash: true})
			page.Items = append(page.Items, item)
		}
		page.NextCursor = result.NextCursor
	case agentfs.SpaceRoot:
		if workspaceRoot(j.project) != "" {
			return page, fs.ErrPermission
		}
		rows, err := s.Blobs.ListTrash(ctx, j.account, cursor, limit+1)
		if err != nil {
			return page, err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			page.NextCursor = rows[limit-1].ID
		}
		for _, row := range rows {
			kind := "file"
			if row.Directory {
				kind = "directory"
			}
			name := (agentfs.Target{Scheme: "local", Path: agentfs.SpaceRoot + row.Path}).String()
			page.Items = append(page.Items, storageTrashItem{ID: fileTrashKind + ":" + row.ID, Kind: kind, Name: name, DeletedAt: row.DeletedAt.UnixMilli()})
		}
	default:
		return page, fs.ErrInvalid
	}
	return page, nil
}

func (s *Service) restoreStorageTrashTool(j job) tool.Tool {
	type input struct {
		ID string `json:"id" description:"The entry ID returned by list_trash."`
	}
	return tool.Func(tool.Definition{Name: "restore_trash", Description: "Restore a listed entry to its original account storage location.",
		Effects: []tool.Effect{tool.EffectWrite}}, func(ctx context.Context, in input) (tool.Result, error) {
		prefix, key, _ := strings.Cut(in.ID, ":")
		var err error
		switch prefix {
		case fileTrashKind:
			if workspaceRoot(j.project) != "" {
				err = fs.ErrPermission
				break
			}
			err = s.Blobs.RestoreTrash(ctx, j.account, key)
		case wikiTrashKind:
			err = s.restoreWikiTrash(ctx, j.account, key)
		default:
			err = fs.ErrInvalid
		}
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult("Restored."), nil
	})
}

func (s *Service) restoreWikiTrash(ctx context.Context, account, key string) error {
	if s.Knowledge == nil {
		return fs.ErrNotExist
	}
	parts := strings.Split(key, ":")
	if len(parts) != 3 || parts[0] == "" {
		return fs.ErrInvalid
	}
	revision, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || revision < 0 {
		return fs.ErrInvalid
	}
	action := "restore_page"
	if parts[1] == "" {
		action = "restore_space"
	}
	operation := agentfs.OperationID(ctx)
	if operation == "" {
		operation = id.New("trash_restore")
	}
	_, err = s.Knowledge.Mutate(ctx, account, operation, knowledge.Mutation{
		Action: action, SpaceID: parts[0], PageID: parts[1], BaseMetadataRevision: &revision,
	})
	return err
}
