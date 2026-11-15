package server

import (
	"context"
	"encoding/json"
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
func (s *Server) SetClaraMessageReaction(ctx context.Context, req *connect.Request[v1.SetClaraMessageReactionRequest]) (*connect.Response[v1.SetClaraMessageReactionResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Agents.Clara.SetUserMessageReaction(ctx, account.ID, req.Msg.Id, req.Msg.MessageId, req.Msg.Emoji)
	return response(&v1.SetClaraMessageReactionResponse{State: asClaraMessageReaction(value)}, s.rpcError(ctx, err))
}

func asClaraMessageReaction(value query.ClaraMessageReaction) *v1.ClaraMessageReactionState {
	return &v1.ClaraMessageReactionState{MessageId: value.MessageID, UserEmoji: value.UserEmoji, ClaraEmoji: value.ClaraEmoji, Version: value.Version}
}

type timelineReactions struct {
	after  int64
	states []*v1.ClaraMessageReactionState
}

func (r *timelineReactions) load(ctx context.Context, q *query.Queries, conversation string, messages []query.Message) error {
	ids := make([]string, 0, len(messages))
	for _, message := range messages {
		ids = append(ids, message.ID)
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	values, err := q.ClaraTimelineReactions(ctx, query.ClaraTimelineReactionsParams{
		MessageIds: string(raw), ReactionsAfter: r.after, ConversationID: conversation,
	})
	if err != nil {
		return err
	}
	for _, value := range values {
		r.states = append(r.states, asClaraMessageReaction(value))
	}
	return nil
}

func (s *Server) GetClaraTimeline(ctx context.Context, req *connect.Request[v1.GetClaraTimelineRequest]) (*connect.Response[v1.GetClaraTimelineResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	reactions := timelineReactions{after: -1}
	if req.Msg.ReactionsAfter != nil {
		reactions.after = req.Msg.GetReactionsAfter()
		if reactions.after < 0 {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
	}
	m, err := s.getTimeline(ctx, account.ID, &v1.GetTimelineRequest{Id: req.Msg.Id, After: req.Msg.After, Before: req.Msg.Before}, &reactions)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return connect.NewResponse(&v1.GetClaraTimelineResponse{Messages: m.Messages, Turns: m.Turns, Cursor: m.Cursor, Process: m.Process, HasOlder: m.HasOlder, Queue: m.Queue, ContextOperations: m.ContextOperations, Reactions: reactions.states}), nil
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
