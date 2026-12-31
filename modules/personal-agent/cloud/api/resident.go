package personalapi

import (
	"context"
	"net/http"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/run"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/api"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

type PersonalAPI struct{ *endpoint.Context }

func (s PersonalAPI) GetClara(ctx context.Context, req *connect.Request[v1.GetClaraRequest]) (*connect.Response[v1.GetClaraResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	c, err := s.Agents.Conversations.Ensure(ctx, account.ID)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := &v1.GetClaraResponse{Presentation: chatapi.AsConversation(c)}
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
	return endpoint.Response(result, s.RPCError(ctx, err))
}

func (s PersonalAPI) residentAccess(ctx context.Context, headers http.Header, id string) error {
	account, err := s.Account(ctx, headers)
	if err != nil {
		return err
	}
	_, err = s.Auth.DB.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(id), residentagent.AccountIDEQ(account.ID)).OnlyID(ctx)
	return s.RPCError(ctx, err)
}

func Forwarded[T any](headers http.Header, message *T) *connect.Request[T] {
	req := connect.NewRequest(message)
	for key, values := range headers {
		req.Header()[key] = values
	}
	return req
}

func (s PersonalAPI) SendClaraMessage(ctx context.Context, req *connect.Request[v1.SendClaraMessageRequest]) (*connect.Response[v1.SendClaraMessageResponse], error) {
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return nil, err
	}
	m := req.Msg
	result, err := chatapi.ChatAPI{Context: s.Context}.SendMessage(ctx, Forwarded(req.Header(), &v1.SendMessageRequest{
		Id: m.Id, Text: m.Text, ReplyTo: m.ReplyTo, RequestId: m.RequestId, AttachmentPaths: m.AttachmentPaths,
		ModelSelection: m.ModelSelection, Mode: m.Mode, QueueAction: m.QueueAction, QueueVersion: m.QueueVersion,
		Draft: m.Draft, ComposerContent: m.ComposerContent, Skills: m.Skills, KnowledgeReferences: m.KnowledgeReferences, KnowledgeContext: m.KnowledgeContext,
	}))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SendClaraMessageResponse{TurnId: result.Msg.TurnId, MessageId: result.Msg.MessageId, Status: result.Msg.Status}), nil
}
func (s PersonalAPI) SetClaraMessageReaction(ctx context.Context, req *connect.Request[v1.SetClaraMessageReactionRequest]) (*connect.Response[v1.SetClaraMessageReactionResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.SetClaraMessageReactionResponse, error) {
		value, err := s.Agents.Messages.React(ctx, accountID, req.Msg.Id, req.Msg.MessageId, req.Msg.Emoji)
		return &v1.SetClaraMessageReactionResponse{State: &v1.ClaraMessageReactionState{
			MessageId: value.MessageID, UserEmoji: value.UserEmoji, ClaraEmoji: value.ClaraEmoji, Version: value.Version,
		}}, err
	})
}

func (s PersonalAPI) GetClaraTimeline(ctx context.Context, req *connect.Request[v1.GetClaraTimelineRequest]) (*connect.Response[v1.GetClaraTimelineResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	clara := chatapi.ClaraTimeline{ReactionsAfter: -1}
	if req.Msg.ReactionsAfter != nil {
		clara.ReactionsAfter = req.Msg.GetReactionsAfter()
		if clara.ReactionsAfter < 0 {
			return nil, s.RPCError(ctx, host.ErrInvalid)
		}
	}
	m, err := chatapi.ChatAPI{Context: s.Context}.ReadTimeline(ctx, account.ID, &v1.GetTimelineRequest{Id: req.Msg.Id, After: req.Msg.After, Before: req.Msg.Before}, &clara)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	return connect.NewResponse(&v1.GetClaraTimelineResponse{
		Messages: m.Messages, Turns: m.Turns, Cursor: m.Cursor, Process: m.Process,
		HasOlder: m.HasOlder, Queue: m.Queue, ContextOperations: m.ContextOperations,
		Reactions: clara.Reactions, TimelineRevision: m.TimelineRevision, HeartbeatRunning: clara.HeartbeatRunning,
	}), nil
}
func (s PersonalAPI) WatchClara(ctx context.Context, req *connect.Request[v1.WatchClaraRequest], stream *connect.ServerStream[v1.WatchClaraResponse]) error {
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return err
	}
	return chatapi.ChatAPI{Context: s.Context}.WatchTimeline(ctx, req.Header(), req.Msg.Id, req.Msg.After, func(event *v1.Event) error { return stream.Send(&v1.WatchClaraResponse{Event: event}) })
}
func (s PersonalAPI) StopClaraRun(ctx context.Context, req *connect.Request[v1.StopClaraRunRequest]) (*connect.Response[v1.StopClaraRunResponse], error) {
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return nil, err
	}
	_, err := chatapi.ChatAPI{Context: s.Context}.StopTurn(ctx, Forwarded(req.Header(), &v1.StopTurnRequest{Id: req.Msg.Id, TurnId: req.Msg.TurnId, ContextOperationId: req.Msg.ContextOperationId}))
	return endpoint.Response(&v1.StopClaraRunResponse{}, err)
}
func (s PersonalAPI) RewriteClaraContext(ctx context.Context, req *connect.Request[v1.RewriteClaraContextRequest]) (*connect.Response[v1.RewriteClaraContextResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if err := s.residentAccess(ctx, req.Header(), req.Msg.Id); err != nil {
		return nil, err
	}
	switch req.Msg.Action {
	case "fold":
		err = s.Agents.Context.Fold(ctx, account.ID, req.Msg.Id)
	case "compress":
		err = s.Agents.Context.Compress(ctx, account.ID, req.Msg.Id)
	default:
		err = host.ErrInvalid
	}
	return endpoint.Response(&v1.RewriteClaraContextResponse{}, s.RPCError(ctx, err))
}
func (s PersonalAPI) FoldConversation(ctx context.Context, req *connect.Request[v1.FoldConversationRequest]) (*connect.Response[v1.FoldConversationResponse], error) {
	return endpoint.AccountAction[v1.FoldConversationResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		c, err := s.Agents.Conversations.Get(ctx, accountID, req.Msg.Id)
		if err == nil && c.Kind != "ordinary" {
			err = host.ErrNotOrdinary
		}
		if err == nil {
			err = s.Agents.Context.Fold(ctx, accountID, req.Msg.Id)
		}
		return err
	})
}
