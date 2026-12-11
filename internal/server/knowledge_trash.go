package server

import (
	"context"

	v1 "clara/internal/rpc/cloud/v1"

	"connectrpc.com/connect"
)

func (s *Server) ListKnowledgeTrash(ctx context.Context, req *connect.Request[v1.ListKnowledgeTrashRequest]) (*connect.Response[v1.ListKnowledgeTrashResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ListKnowledgeTrashRequest) (*v1.ListKnowledgeTrashResponse, error) {
		page, err := s.Knowledge.SearchTrash(ctx, actor, msg.Query, msg.Cursor)
		result := &v1.ListKnowledgeTrashResponse{NextCursor: page.NextCursor}
		for _, item := range page.Items {
			result.Items = append(result.Items, &v1.KnowledgeTrashItem{
				SpaceId: item.SpaceID, PageId: item.PageID, Name: item.Name,
				SpaceName: item.SpaceName, DeletedAt: item.DeletedAt, CanPurge: item.CanPurge,
			})
		}
		return result, err
	})
}

func (s *Server) PurgeKnowledgeTrash(ctx context.Context, req *connect.Request[v1.KnowledgePageKey]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgePageKey) (*v1.KnowledgeEmpty, error) {
		return &v1.KnowledgeEmpty{}, s.Knowledge.PurgeTrash(ctx, actor, msg.SpaceId, msg.PageId)
	})
}

func (s *Server) ClearKnowledgeTrash(ctx context.Context, req *connect.Request[v1.KnowledgeEmpty]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, _ *v1.KnowledgeEmpty) (*v1.KnowledgeEmpty, error) {
		return &v1.KnowledgeEmpty{}, s.Knowledge.ClearTrash(ctx, actor)
	})
}
