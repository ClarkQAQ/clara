package server

import (
	"context"
	"net/http"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/db/query"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

func (s *Server) GetClara(ctx context.Context, req *connect.Request[v1.GetClaraRequest]) (*connect.Response[v1.GetClaraResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	c, err := s.Agents.Clara.Ensure(ctx, account.ID)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	state, err := s.Agents.DB.Q.ResidentPresentationState(ctx, c.ID)
	result := &v1.GetClaraResponse{Presentation: asConversation(c), State: state.State, ContextVersion: state.ContextVersion}
	return response(result, s.rpcError(ctx, err))
}

func (s *Server) residentAccess(ctx context.Context, headers http.Header, id string) error {
	account, err := s.account(ctx, headers)
	if err != nil {
		return err
	}
	_, err = s.Agents.DB.Q.ResidentIDForAccount(ctx, query.ResidentIDForAccountParams{ID: id, AccountID: account.ID})
	return s.rpcError(ctx, err)
}

func forwarded[T any](headers http.Header, message *T) *connect.Request[T] {
	req := connect.NewRequest(message)
	for key, values := range headers {
		req.Header()[key] = values
	}
	return req
}

func (s *Server) SendClaraMessage(ctx context.Context, req *connect.Request[v1.SendClaraMessageRequest]) (*connect.Response[v1.SendClaraMessageResponse], error) {
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return nil, err
	}
	m := req.Msg
	result, err := s.SendMessage(ctx, forwarded(req.Header(), &v1.SendMessageRequest{Id: m.Id, Text: m.Text, ReplyTo: m.ReplyTo, RequestId: m.RequestId, AttachmentPaths: m.AttachmentPaths, ModelSelection: m.ModelSelection, Mode: m.Mode, QueueAction: m.QueueAction, QueueVersion: m.QueueVersion, Draft: m.Draft, Skills: m.Skills}))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SendClaraMessageResponse{TurnId: result.Msg.TurnId, MessageId: result.Msg.MessageId, Status: result.Msg.Status}), nil
}
func (s *Server) GetClaraTimeline(ctx context.Context, req *connect.Request[v1.GetClaraTimelineRequest]) (*connect.Response[v1.GetClaraTimelineResponse], error) {
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return nil, err
	}
	result, err := s.GetTimeline(ctx, forwarded(req.Header(), &v1.GetTimelineRequest{Id: req.Msg.Id, After: req.Msg.After, Before: req.Msg.Before}))
	if err != nil {
		return nil, err
	}
	m := result.Msg
	return connect.NewResponse(&v1.GetClaraTimelineResponse{Messages: m.Messages, Turns: m.Turns, Cursor: m.Cursor, Process: m.Process, HasOlder: m.HasOlder, Queue: m.Queue, ContextOperations: m.ContextOperations}), nil
}
func (s *Server) WatchClara(ctx context.Context, req *connect.Request[v1.WatchClaraRequest], stream *connect.ServerStream[v1.WatchClaraResponse]) error {
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return err
	}
	return s.watchTimeline(ctx, req.Header(), req.Msg.Id, req.Msg.After, func(event *v1.Event) error { return stream.Send(&v1.WatchClaraResponse{Event: event}) })
}
func (s *Server) StopClaraRun(ctx context.Context, req *connect.Request[v1.StopClaraRunRequest]) (*connect.Response[v1.StopClaraRunResponse], error) {
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return nil, err
	}
	_, err := s.StopTurn(ctx, forwarded(req.Header(), &v1.StopTurnRequest{Id: req.Msg.Id, TurnId: req.Msg.TurnId, ContextOperationId: req.Msg.ContextOperationId}))
	return response(&v1.StopClaraRunResponse{}, err)
}
func (s *Server) RewriteClaraContext(ctx context.Context, req *connect.Request[v1.RewriteClaraContextRequest]) (*connect.Response[v1.RewriteClaraContextResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return nil, err
	}
	switch req.Msg.Action {
	case "fold":
		err = s.Agents.Fold(ctx, account.ID, req.Msg.Id)
	case "compress":
		err = s.Agents.Compress(ctx, account.ID, req.Msg.Id)
	default:
		err = agent.ErrInvalid
	}
	return response(&v1.RewriteClaraContextResponse{}, s.rpcError(ctx, err))
}
func (s *Server) FoldConversation(ctx context.Context, req *connect.Request[v1.FoldConversationRequest]) (*connect.Response[v1.FoldConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	c, err := s.Agents.Get(ctx, account.ID, req.Msg.Id)
	if err == nil && c.Kind != "ordinary" {
		err = agent.ErrNotOrdinary
	}
	if err == nil {
		err = s.Agents.Fold(ctx, account.ID, req.Msg.Id)
	}
	return response(&v1.FoldConversationResponse{}, s.rpcError(ctx, err))
}
