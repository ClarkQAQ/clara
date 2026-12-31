package workspace

import (
	"context"

	ent "clara/ent/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
)

func (s *Service) WorkspaceOptions(j turnstate.Job) agentfs.WorkspaceOptions {
	options := j.WorkspaceOptions()
	if j.Conversation != "" {
		options.ConversationFiles = &agentfs.ConversationFileAccess{
			ConversationID: j.Conversation,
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
					entries, err = s.Blobs.ListChatFolder(ctx, tx, j.Account, j.Conversation, name)
					return err
				})
				return entries, err
			},
			Search: func(ctx context.Context, name, query, cursor string, limit int) (blob.SearchPage, error) {
				return s.Blobs.SearchConversationWorkspaceFiles(ctx, j.Account, j.Conversation, name, query, cursor, limit)
			},
		}
	}
	if s.Knowledge != nil {
		options.Collaboration = s.Knowledge
		options.AgentName = "Agent"
		if j.Kind == "clara" {
			options.AgentName = "Clara"
		}
	}
	return options
}

func (s *Service) conversationWorkspaceFiles(ctx context.Context, tx *ent.Tx, j turnstate.Job, name string) ([]blob.DownloadContent, error) {
	return s.Blobs.ConversationWorkspaceFiles(ctx, tx, j.Account, j.Conversation, name)
}

func (s *Service) WorkspaceNamespace(j turnstate.Job) agentfs.Namespace {
	return agentfs.Namespace{Store: s.Blobs, Account: j.Account, Root: turnstate.WorkspaceRoot(j.Project), WorkspaceOptions: s.WorkspaceOptions(j)}
}
