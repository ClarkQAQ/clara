package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"clara-cloud/ent"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/entstore"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/tool/fs/hashline"
)

func (j job) remoteWorkspaceAllowed() bool {
	return j.kind == "clara" || j.kind == "ordinary"
}

func (s *Service) workspaceOptions(j job) agentfs.WorkspaceOptions {
	options := j.workspaceOptions()
	if j.conversation != "" {
		options.ConversationFiles = &agentfs.ConversationFileAccess{
			ConversationID: j.conversation,
			Resolve: func(ctx context.Context, name string) ([]blob.DownloadContent, error) {
				var content []blob.DownloadContent
				err := s.DB.Read(ctx, func(tx *ent.Tx) error {
					var err error
					content, err = s.conversationWorkspaceFiles(ctx, tx, j, name)
					return err
				})
				return content, err
			},
			Search: func(ctx context.Context, name, query, cursor string, limit int) (blob.SearchPage, error) {
				return s.Blobs.SearchConversationWorkspaceFiles(ctx, j.account, j.conversation, name, query, cursor, limit)
			},
		}
	}
	if s.Knowledge != nil {
		options.Wiki = s.Knowledge
	}
	return options
}

func (s *Service) conversationWorkspaceFiles(ctx context.Context, tx *ent.Tx, j job, name string) ([]blob.DownloadContent, error) {
	return s.Blobs.ConversationWorkspaceFiles(ctx, tx, j.account, j.conversation, name)
}

func (s *Service) workspaceNamespace(j job) agentfs.Namespace {
	return agentfs.Namespace{Store: s.Blobs, Account: j.account, Root: workspaceRoot(j.project), WorkspaceOptions: s.workspaceOptions(j)}
}

func workspaceToolName(name string) bool {
	switch name {
	case "stat", "list", "read", "write", "edit", "copy", "move", "remove", "mkdir", "set_meta", "search", "glob", "grep", "exec_command", "pwd", "list_trash", "restore_trash":
		return true
	default:
		return false
	}
}

func sensitiveWorkspacePath(name string) bool {
	for _, root := range [...]string{agentfs.WikiRoot, agentfs.SharedRoot, agentfs.SharedSkillsRoot} {
		if name == root || strings.HasPrefix(name, root+"/") {
			return true
		}
	}
	return false
}

func workspacePrivateInput(name, input, cwd, root string) bool {
	if !workspaceToolName(name) {
		return false
	}
	var in struct{ Path, From, To, Workdir, Input, Cmd, ID string }
	if json.Unmarshal([]byte(input), &in) != nil {
		return false
	}
	resolve := func(raw string) string {
		target, err := agentfs.ResolveWorkspace(raw, cwd, root)
		if err == nil && target.Scheme == "local" {
			return target.Path
		}
		return ""
	}
	if name == "edit" {
		patch, err := hashline.Parse(in.Input)
		return err == nil && slices.ContainsFunc(patch.Sections, func(section hashline.Section) bool {
			return sensitiveWorkspacePath(resolve(section.Path)) || section.File.MoveTo != "" && sensitiveWorkspacePath(resolve(section.File.MoveTo))
		})
	}
	if name == "exec_command" {
		return sensitiveWorkspacePath(resolve(in.Workdir)) || strings.Contains(in.Cmd, agentfs.WikiRoot) || strings.Contains(in.Cmd, agentfs.SharedRoot)
	}
	if name == "copy" || name == "move" {
		return sensitiveWorkspacePath(resolve(in.From)) || sensitiveWorkspacePath(resolve(in.To))
	}
	if name == "search" && in.Path == "" {
		return true
	}
	if name == "restore_trash" {
		return strings.HasPrefix(in.ID, wikiTrashKind+":")
	}
	path := resolve(in.Path)
	return sensitiveWorkspacePath(path) || ((name == "search" || name == "glob" || name == "grep") && (path == "/" || path == agentfs.MountRoot))
}

func (k *knowledgeSession) protectWorkspace(items []tool.Tool) []tool.Tool {
	protected := slices.Clone(items)
	for i, item := range protected {
		name := item.Info().Name
		if !workspaceToolName(name) {
			continue
		}
		protected[i] = callTool{Tool: item, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
			accesses := make(map[agentfs.Access]struct{})
			var mu sync.Mutex
			var tooMany bool
			var operation string
			if name == "edit" || name == "write" || name == "restore_trash" {
				operation = knowledgeEditID(k.job.turn, call.ID)
			}
			ctx = agentfs.WithWorkspaceAccess(ctx, operation, func(access agentfs.Access) {
				mu.Lock()
				defer mu.Unlock()
				if _, exists := accesses[access]; !exists && len(accesses) == 256 {
					tooMany = true
					return
				}
				accesses[access] = struct{}{}
			})
			result, err := item.Run(entstore.WithoutDebugLogging(ctx), call)
			mu.Lock()
			defer mu.Unlock()
			if len(accesses) == 0 {
				return result, err
			}
			k.used.Store(true)
			if tooMany {
				return tool.ErrorResult("The read range is too large. Narrow the path or query."), nil
			}
			if err != nil {
				result = tool.ErrorResult(err.Error())
			}
			references := make([]agentfs.Access, 0, len(accesses))
			for access := range accesses {
				references = append(references, access)
			}
			return k.protectResult(result, knowledgePayload{workspace: references})
		}}
	}
	return protected
}

func (k *knowledgeSession) permitsWorkspaceExpansion(ctx context.Context, accesses []agentfs.Access) bool {
	namespace := k.service.workspaceNamespace(k.job)
	for _, access := range accesses {
		if access.Trash {
			if k.service.Knowledge == nil || k.service.Knowledge.AuthorizeTrashReference(ctx, k.job.account, access.Path, access.ID) != nil {
				return false
			}
			continue
		}
		item, err := namespace.Stat(ctx, access.Path)
		if err != nil || access.ID != "" && item.ID != access.ID {
			return false
		}
	}
	return true
}
