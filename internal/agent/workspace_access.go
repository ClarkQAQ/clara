package agent

import (
	"context"
	"strings"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent"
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
			ListFolder: func(ctx context.Context, name string) ([]blob.Entry, error) {
				var entries []blob.Entry
				err := s.DB.Read(ctx, func(tx *ent.Tx) error {
					var err error
					entries, err = s.Blobs.ListChatFolder(ctx, tx, j.account, j.conversation, name)
					return err
				})
				return entries, err
			},
			Search: func(ctx context.Context, name, query, cursor string, limit int) (blob.SearchPage, error) {
				return s.Blobs.SearchConversationWorkspaceFiles(ctx, j.account, j.conversation, name, query, cursor, limit)
			},
		}
	}
	if s.Knowledge != nil {
		options.Collaboration = s.Knowledge
		options.AgentName = "Agent"
		if j.kind == "clara" {
			options.AgentName = "Clara"
		}
	}
	return options
}

func (s *Service) conversationWorkspaceFiles(ctx context.Context, tx *ent.Tx, j job, name string) ([]blob.DownloadContent, error) {
	return s.Blobs.ConversationWorkspaceFiles(ctx, tx, j.account, j.conversation, name)
}

func (s *Service) workspaceNamespace(j job) agentfs.Namespace {
	return agentfs.Namespace{Store: s.Blobs, Account: j.account, Root: workspaceRoot(j.project), WorkspaceOptions: s.workspaceOptions(j)}
}

func sensitiveWorkspacePath(name string) bool {
	for _, root := range [...]string{agentfs.SharedRoot} {
		if name == root || strings.HasPrefix(name, root+"/") {
			return true
		}
	}
	return false
}
