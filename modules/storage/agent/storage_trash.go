package library

import (
	"context"
	"io/fs"
	"strings"

	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/tool"
)

const fileTrashKind = "file"

type storageTrashItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	DeletedAt int64  `json:"deleted_at"`
}

type StorageTrashPage struct {
	Items      []storageTrashItem `json:"items"`
	NextCursor string             `json:"next_cursor,omitempty"`
}

func (s *Service) listTrash(j turnstate.Job) tool.Tool {
	type input struct {
		Path   string `json:"path,omitempty" description:"Use local:///mnt for all library entries. Defaults to the account workspace."`
		Cursor string `json:"cursor,omitempty" description:"The next_cursor for the same trash location."`
	}
	return tool.Func(tool.Definition{Name: "clara__library__list_trash", OutputSchema: tool.ResultSchema[StorageTrashPage](), Description: "List entries that can be restored from account storage trash.",
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}, func(ctx context.Context, in input) (tool.Result, error) {
		if in.Path == "" {
			in.Path = agentfs.MountRoot
		}
		target, err := agentfs.ResolveWorkspace(in.Path, agentfs.DefaultCwd, turnstate.WorkspaceRoot(j.Project))
		if err != nil || target.Scheme != "local" || target.Path != agentfs.MountRoot {
			return tool.ErrorResult("Use local:///mnt as path for account trash."), nil
		}
		page, err := s.storageTrash(ctx, j, target.Path, in.Cursor)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.JSONResult(page)
	})
}

func (s *Service) storageTrash(ctx context.Context, j turnstate.Job, path, cursor string) (StorageTrashPage, error) {
	const limit = 12
	page := StorageTrashPage{Items: []storageTrashItem{}}
	switch path {
	case agentfs.MountRoot:
		if turnstate.WorkspaceRoot(j.Project) != "" {
			return page, fs.ErrPermission
		}
		rows, err := s.Blobs.ListTrash(ctx, j.Account, cursor, limit+1)
		if err != nil {
			return page, err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			page.NextCursor = rows[limit-1].Cursor()
		}
		for _, row := range rows {
			kind := "file"
			if row.Directory {
				kind = "directory"
			}
			name := (agentfs.Target{Scheme: "local", Path: agentfs.MountRoot + row.Path}).String()
			page.Items = append(page.Items, storageTrashItem{ID: fileTrashKind + ":" + row.ID, Kind: kind, Name: name, DeletedAt: row.DeletedAt.UnixMilli()})
		}
	default:
		return page, fs.ErrInvalid
	}
	return page, nil
}

func (s *Service) restoreTrash(j turnstate.Job) tool.Tool {
	type input struct {
		ID string `json:"id" description:"The entry ID returned by clara__library__list_trash."`
	}
	return tool.Func(tool.Definition{Name: "clara__library__restore_trash", OutputSchema: tool.TextSchema(), Description: "Restore a listed entry to its original account storage location.",
		Effects: []tool.Effect{tool.EffectWrite}}, func(ctx context.Context, in input) (tool.Result, error) {
		prefix, key, _ := strings.Cut(in.ID, ":")
		if prefix != fileTrashKind || key == "" {
			return tool.ErrorResult("Use the full file:<id> returned by clara__library__list_trash."), nil
		}
		if turnstate.WorkspaceRoot(j.Project) != "" {
			return tool.ErrorResult(fs.ErrPermission.Error()), nil
		}
		if err := s.Blobs.RestoreTrash(ctx, j.Account, key); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult("Restored."), nil
	})
}
