package server

import (
	"context"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/db/query"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

func (s *Server) ListConversationActivity(ctx context.Context, req *connect.Request[v1.ListConversationActivityRequest]) (*connect.Response[v1.ListConversationActivityResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	rows, err := s.Agents.DB.Q.ListConversationActivity(ctx, account.ID)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := &v1.ListConversationActivityResponse{Activities: make([]*v1.ConversationActivity, 0, len(rows))}
	for _, row := range rows {
		result.Activities = append(result.Activities, asConversationActivity(row))
	}
	return connect.NewResponse(result), nil
}

func asConversationActivity(row query.ListConversationActivityRow) *v1.ConversationActivity {
	return &v1.ConversationActivity{
		Id: row.ID, Title: row.Title, TitlePending: row.TitlePending != 0, State: row.State, Locked: row.Locked != 0,
		LatestReplySequence: row.LatestReplySequence, ReadSequence: row.ReadSequence, Preview: row.Preview,
	}
}

func (s *Server) MarkConversationRead(ctx context.Context, req *connect.Request[v1.MarkConversationReadRequest]) (*connect.Response[v1.MarkConversationReadResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	if msg.Id == "" || msg.ThroughMessageSequence <= 0 {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	sequence, err := s.Agents.DB.Q.MarkConversationRead(ctx, query.MarkConversationReadParams{
		AccountID: account.ID, ConversationID: msg.Id, ThroughMessageSequence: msg.ThroughMessageSequence,
	})
	return response(&v1.MarkConversationReadResponse{ReadSequence: sequence}, s.rpcError(ctx, err))
}

func (s *Server) SetConversationLocked(ctx context.Context, req *connect.Request[v1.SetConversationLockedRequest]) (*connect.Response[v1.SetConversationLockedResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Agents.SetLocked(ctx, account.ID, req.Msg.Id, req.Msg.Locked)
	return response(&v1.SetConversationLockedResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
}
