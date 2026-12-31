package session

import (
	"context"
	"fmt"

	ent "clara/ent/cloud"
	chatsearch "clara/internal/selected/chat/cloud/search"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/tool"
	sessiontool "clara/pkg/tool/session"
)

func (s *Service) Tools(j turnstate.Job) []tool.Tool {
	role := sessiontool.Ordinary
	if j.Kind == "clara" {
		role = sessiontool.Personal
	}
	return Tools(j.Conversation, role, func(ctx context.Context, in sessiontool.Input) (any, error) {
		var page chatsearch.ConversationSearchPage
		err := s.DB.Read(ctx, func(tx *ent.Tx) error {
			var err error
			query := chatsearch.ConversationSearch{Query: in.Query, Cursor: in.Cursor, Limit: in.Limit, Archived: in.Archived, ProjectID: in.ProjectID, Sort: in.Sort}
			page, err = query.Page(ctx, tx, j.Account, j.Conversation, true, s.Blobs.Limits().SearchBytes)
			return err
		})
		return page, err
	}, func(ctx context.Context, call string, req Request) (any, error) {
		return s.runManagement(ctx, j, call, req)
	})
}

func (s *Service) runManagement(ctx context.Context, j turnstate.Job, call string, in Request) (any, error) {
	if message := in.ValidationError(); message != "" {
		return nil, fmt.Errorf("%s", message)
	}
	if err := s.resolveManagedReference(ctx, j.Account, &in); err != nil {
		return nil, err
	}
	result, err := s.Manage(ctx, j, call, in)
	if err != nil {
		return nil, err
	}
	return s.projectManagedReferences(ctx, j.Account, in.ID, result), nil
}
