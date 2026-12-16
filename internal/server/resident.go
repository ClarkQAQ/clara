package server

import (
	"context"
	"net/http"

	"clara/internal/agent"
	"clara/internal/db/ent"
	"clara/internal/db/ent/agentcontext"
	"clara/internal/db/ent/claramessagereaction"
	"clara/internal/db/ent/contextoperation"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/ent/run"
	v1 "clara/internal/rpc/cloud/v1"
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
	result := &v1.GetClaraResponse{Presentation: asConversation(c)}
	err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		resident, err := tx.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(c.ID), residentagent.AccountIDEQ(account.ID)).Only(ctx)
		if err != nil {
			return err
		}
		working, err := tx.AgentContext.Query().Where(agentcontext.ConversationIDEQ(c.ID)).Select(agentcontext.FieldVersion).Only(ctx)
		if err != nil {
			return err
		}
		result.ContextVersion, result.State = working.Version, "idle"
		stopping, err := tx.ContextOperation.Query().Where(contextoperation.ConversationIDEQ(c.ID), contextoperation.StateEQ(contextoperation.StateStopping)).Exist(ctx)
		if err != nil {
			return err
		}
		if stopping {
			result.State = string(contextoperation.StateStopping)
			return nil
		}
		if resident.Paused {
			result.State = "paused"
		}
		active, err := tx.Run.Query().Where(run.ConversationIDEQ(c.ID), run.KindEQ(run.KindClara), run.BackgroundTickEQ(false),
			run.Or(run.StateIn(run.StateRunning, run.StateQueued, run.StateStopping), run.And(run.StateEQ(run.StateInterrupted), run.Acknowledged(false)))).
			Select(run.FieldState).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range active {
			if row.State == run.StateStopping {
				result.State = string(row.State)
				break
			}
			if resident.Paused {
				continue
			}
			if row.State == run.StateInterrupted {
				result.State = "blocked"
				break
			}
			result.State = string(row.State)
		}
		return nil
	})
	return response(result, s.rpcError(ctx, err))
}

func (s *Server) residentAccess(ctx context.Context, headers http.Header, id string) error {
	account, err := s.account(ctx, headers)
	if err != nil {
		return err
	}
	_, err = s.Auth.DB.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(id), residentagent.AccountIDEQ(account.ID)).OnlyID(ctx)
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
	result, err := s.SendMessage(ctx, forwarded(req.Header(), &v1.SendMessageRequest{
		Id: m.Id, Text: m.Text, ReplyTo: m.ReplyTo, RequestId: m.RequestId, AttachmentPaths: m.AttachmentPaths,
		ModelSelection: m.ModelSelection, Mode: m.Mode, QueueAction: m.QueueAction, QueueVersion: m.QueueVersion,
		Draft: m.Draft, ComposerContent: m.ComposerContent, Skills: m.Skills, KnowledgeReferences: m.KnowledgeReferences, KnowledgeContext: m.KnowledgeContext,
	}))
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
	return response(&v1.SetClaraMessageReactionResponse{State: &v1.ClaraMessageReactionState{
		MessageId: value.MessageID, UserEmoji: value.UserEmoji, ClaraEmoji: value.ClaraEmoji, Version: value.Version,
	}}, s.rpcError(ctx, err))
}

type claraTimeline struct {
	reactionsAfter   int64
	reactions        []*v1.ClaraMessageReactionState
	heartbeatRunning bool
}

func (r *claraTimeline) loadReactions(ctx context.Context, tx *ent.Tx, conversation string, messages []*ent.Message) error {
	ids := make([]int64, 0, len(messages))
	for _, message := range messages {
		ids = append(ids, message.ID)
	}
	selected := claramessagereaction.MessageIDIn(ids...)
	if r.reactionsAfter >= 0 {
		selected = claramessagereaction.Or(selected, claramessagereaction.And(claramessagereaction.VersionGT(r.reactionsAfter),
			claramessagereaction.HasMessageWith(message.ConversationIDEQ(conversation))))
	}
	values, err := tx.ClaraMessageReaction.Query().Where(selected).Order(ent.Asc(claramessagereaction.FieldVersion)).
		WithMessage(func(q *ent.MessageQuery) { q.Select(message.FieldKey) }).All(ctx)
	if err != nil {
		return err
	}
	for _, value := range values {
		r.reactions = append(r.reactions, &v1.ClaraMessageReactionState{
			MessageId: value.Edges.Message.Key, UserEmoji: value.UserEmoji, ClaraEmoji: value.ClaraEmoji, Version: value.Version,
		})
	}
	return nil
}

func (s *Server) GetClaraTimeline(ctx context.Context, req *connect.Request[v1.GetClaraTimelineRequest]) (*connect.Response[v1.GetClaraTimelineResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	clara := claraTimeline{reactionsAfter: -1}
	if req.Msg.ReactionsAfter != nil {
		clara.reactionsAfter = req.Msg.GetReactionsAfter()
		if clara.reactionsAfter < 0 {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
	}
	m, err := s.getTimeline(ctx, account.ID, &v1.GetTimelineRequest{Id: req.Msg.Id, After: req.Msg.After, Before: req.Msg.Before}, &clara)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return connect.NewResponse(&v1.GetClaraTimelineResponse{
		Messages: m.Messages, Turns: m.Turns, Cursor: m.Cursor, Process: m.Process,
		HasOlder: m.HasOlder, Queue: m.Queue, ContextOperations: m.ContextOperations,
		Reactions: clara.reactions, TimelineRevision: m.TimelineRevision, HeartbeatRunning: clara.heartbeatRunning,
	}), nil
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
