package chatapi

import (
	"context"
	"errors"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/admin/cloud/api"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/errs"
	"connectrpc.com/connect"
)

func (s ChatAPI) SaveTemporaryConversation(ctx context.Context, req *connect.Request[v1.SaveTemporaryConversationRequest]) (*connect.Response[v1.SaveTemporaryConversationResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.SaveTemporaryConversationResponse, error) {
		value, err := s.Agents.Conversations.SaveTemporaryConversation(ctx, accountID, req.Msg.Id)
		return &v1.SaveTemporaryConversationResponse{Conversation: AsConversation(value)}, err
	})
}

func (s ChatAPI) DiscardTemporaryConversation(ctx context.Context, req *connect.Request[v1.DiscardTemporaryConversationRequest]) (*connect.Response[v1.DiscardTemporaryConversationResponse], error) {
	return endpoint.AccountAction[v1.DiscardTemporaryConversationResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Agents.Conversations.DiscardTemporaryConversation(ctx, accountID, req.Msg.Id)
	})
}

func (s ChatAPI) BranchConversation(ctx context.Context, req *connect.Request[v1.BranchConversationRequest]) (*connect.Response[v1.BranchConversationResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.BranchConversationResponse, error) {
		item, err := s.Agents.Conversations.BranchWithTitlePrefix(ctx, accountID, req.Msg.Id, req.Msg.Title, req.Msg.MessageId, req.Msg.TitlePrefix)
		return &v1.BranchConversationResponse{Conversation: AsConversation(item)}, err
	})
}

func (s ChatAPI) RegenerateReply(ctx context.Context, req *connect.Request[v1.RegenerateReplyRequest]) (*connect.Response[v1.RegenerateReplyResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.RegenerateReplyResponse, error) {
		msg := req.Msg
		var edit *chats.TurnInputEdit
		if msg.Edit != nil {
			edit = &chats.TurnInputEdit{MessageID: msg.Edit.MessageId, Text: msg.Edit.Text, RequestID: msg.Edit.RequestId, ComposerContent: composerContent(msg.Edit.ComposerContent)}
		}
		turn, err := s.Agents.Conversations.Regenerate(ctx, accountID, msg.Id, msg.GetTurnId(), msg.GetMessageId(), asModelSelection(msg.ModelSelection), edit)
		return &v1.RegenerateReplyResponse{TurnId: turn, EditPending: err == nil && edit != nil && turn == ""}, err
	})
}

func (s ChatAPI) ContinueTurn(ctx context.Context, req *connect.Request[v1.ContinueTurnRequest]) (*connect.Response[v1.ContinueTurnResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.ContinueTurnResponse, error) {
		msg := req.Msg
		err := s.Agents.Conversations.ContinueTurn(ctx, accountID, msg.Id, msg.TurnId, msg.FailureSequence, asModelSelection(msg.ModelSelection))
		return &v1.ContinueTurnResponse{TurnId: msg.TurnId}, err
	})
}

func (s ChatAPI) CompressConversation(ctx context.Context, req *connect.Request[v1.CompressConversationRequest]) (*connect.Response[v1.CompressConversationResponse], error) {
	return endpoint.AccountAction[v1.CompressConversationResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Agents.Context.Compress(ctx, accountID, req.Msg.Id)
	})
}

func (s ChatAPI) SetPlanMode(ctx context.Context, req *connect.Request[v1.SetPlanModeRequest]) (*connect.Response[v1.SetPlanModeResponse], error) {
	return endpoint.AccountAction[v1.SetPlanModeResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Agents.Conversations.SetPlanMode(ctx, accountID, req.Msg.Id, req.Msg.Enabled)
	})
}

func (s ChatAPI) ApprovePlan(ctx context.Context, req *connect.Request[v1.ApprovePlanRequest]) (*connect.Response[v1.ApprovePlanResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.ApprovePlanResponse, error) {
		msg := req.Msg
		turn, err := s.Agents.Conversations.ApprovePlanWithDisplayText(ctx, accountID, msg.Id, msg.MessageId, msg.DisplayText, asModelSelection(msg.ModelSelection))
		return &v1.ApprovePlanResponse{TurnId: turn}, err
	})
}

func asConversationPlan(value *ent.ConversationPlan) *v1.ConversationPlan {
	if value == nil {
		return nil
	}
	return &v1.ConversationPlan{Id: value.ID, State: value.State, TurnId: value.TurnID,
		Summary: value.Summary, DurationMs: value.DurationMs, RunningSince: value.RunningSince}
}

func (s ChatAPI) ControlPlan(ctx context.Context, req *connect.Request[v1.ControlPlanRequest]) (*connect.Response[v1.ControlPlanResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.ControlPlanResponse, error) {
		msg := req.Msg
		plan, turn, err := s.Agents.Conversations.ControlPlan(ctx, accountID, msg.Id, msg.PlanId, msg.Action)
		return &v1.ControlPlanResponse{Plan: asConversationPlan(plan), TurnId: turn}, err
	})
}

func (s ChatAPI) SetMessageFeedback(ctx context.Context, req *connect.Request[v1.SetMessageFeedbackRequest]) (*connect.Response[v1.SetMessageFeedbackResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	feedback := msg.GetFeedback()
	if !adminapi.ValidMessageFeedback(feedback) {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	revision, err := s.Agents.Conversations.SetMessageFeedback(ctx, account.ID, msg.Id, msg.MessageId, int64(feedback))
	return endpoint.Response(&v1.SetMessageFeedbackResponse{Feedback: feedback, FeedbackRevision: revision}, s.RPCError(ctx, err))
}

func (s ChatAPI) GetToolCallDetails(ctx context.Context, req *connect.Request[v1.GetToolCallDetailsRequest]) (*connect.Response[v1.GetToolCallDetailsResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.GetToolCallDetailsResponse, error) {
		if s.Agents.Inspection == nil {
			return nil, endpoint.PublicConnectError(connect.CodeUnavailable, "agent_unavailable", "Agent is unavailable")
		}
		input, output, more, err := s.Agents.Inspection.ToolCallPage(ctx, accountID, req.Msg.Id, req.Msg.CallSequence, req.Msg.Offset)
		return &v1.GetToolCallDetailsResponse{
			Input: input.Detail, Output: output.Detail, Status: output.Status,
			InputTruncated: input.Clipped, OutputTruncated: output.Clipped, NextOffset: output.Offset, HasMore: more, Incomplete: output.Incomplete,
		}, err
	})
}

func (s ChatAPI) ConfirmInterruptedTurn(ctx context.Context, req *connect.Request[v1.ConfirmInterruptedTurnRequest]) (*connect.Response[v1.ConfirmInterruptedTurnResponse], error) {
	return endpoint.AccountAction[v1.ConfirmInterruptedTurnResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Agents.Conversations.ConfirmInterruptedAt(ctx, accountID, req.Msg.Id, req.Msg.TurnId, req.Msg.ConfirmationSequence)
	})
}

func (s ChatAPI) RetryChannelDelivery(ctx context.Context, req *connect.Request[v1.RetryChannelDeliveryRequest]) (*connect.Response[v1.RetryChannelDeliveryResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if m.BatchId == "" {
		err = s.Channels.Retry(ctx, account.ID, m.Id, m.TurnId, m.MessageId)
	} else {
		err = s.Channels.ResolveDelivery(ctx, account.ID, m.Id, m.TurnId, m.MessageId, m.BatchId, m.Revision, false)
	}
	return endpoint.Response(&v1.RetryChannelDeliveryResponse{}, s.deliveryActionError(ctx, m.BatchId, err))
}

func (s ChatAPI) ConfirmChannelDelivery(ctx context.Context, req *connect.Request[v1.ConfirmChannelDeliveryRequest]) (*connect.Response[v1.ConfirmChannelDeliveryResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	err = s.Channels.ResolveDelivery(ctx, account.ID, m.Id, m.TurnId, m.MessageId, m.BatchId, m.Revision, true)
	return endpoint.Response(&v1.ConfirmChannelDeliveryResponse{}, s.deliveryActionError(ctx, m.BatchId, err))
}

func (s ChatAPI) deliveryActionError(ctx context.Context, batch string, err error) error {
	if batch != "" && ent.IsNotFound(err) {
		return endpoint.PublicConnectError(connect.CodeAborted, "delivery_changed", "This delivery changed. Check the latest status before trying again")
	}
	return s.RPCError(ctx, err)
}

func (s ChatAPI) SetConversationPresentation(ctx context.Context, req *connect.Request[v1.SetConversationPresentationRequest]) (*connect.Response[v1.SetConversationPresentationResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.SetConversationPresentationResponse, error) {
		msg := req.Msg
		item, err := s.Agents.Conversations.SetPresentation(ctx, accountID, msg.Id, chats.Presentation{Title: msg.Title, Color: msg.Color, Pinned: msg.Pinned, ModelAlias: msg.ModelAlias, Effort: msg.ReasoningEffort, RuntimeMode: msg.RuntimeMode, AvatarPath: msg.AvatarPath})
		return &v1.SetConversationPresentationResponse{Conversation: AsConversation(item)}, err
	})
}

func (s ChatAPI) ControlClara(ctx context.Context, req *connect.Request[v1.ControlClaraRequest]) (*connect.Response[v1.ControlClaraResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.ControlClaraResponse, error) {
		action := map[v1.ClaraAction]string{
			v1.ClaraAction_CLARA_ACTION_PAUSE:          "pause",
			v1.ClaraAction_CLARA_ACTION_RESTART:        "restart",
			v1.ClaraAction_CLARA_ACTION_RESET:          "reset",
			v1.ClaraAction_CLARA_ACTION_CLEAR_MESSAGES: "clear_messages",
		}[req.Msg.Action]
		item, err := s.Agents.Conversations.ControlClara(ctx, accountID, req.Msg.Id, action)
		return &v1.ControlClaraResponse{Conversation: AsConversation(item)}, err
	})
}

func (s ChatAPI) TerminalAction(ctx context.Context, req *connect.Request[v1.TerminalActionRequest]) (*connect.Response[v1.TerminalActionResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	raw, err := s.Agents.Terminals.Action(ctx, account.ID, req.Msg.Id, req.Msg.Actor, []byte(req.Msg.ActionJson))
	return endpoint.Response(&v1.TerminalActionResponse{ResultJson: string(raw)}, s.TerminalError(ctx, err))
}

func (s ChatAPI) TerminalError(ctx context.Context, err error) error {
	switch {
	case errs.IsCode(err, errs.CodeUnsupported):
		return endpoint.ConnectError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, terminal.ErrNameExists):
		return endpoint.ConnectError(connect.CodeAlreadyExists, err)
	case errs.IsCode(err, errs.CodeNotFound):
		return endpoint.ConnectError(connect.CodeNotFound, err)
	case errs.IsCode(err, errs.CodeForbidden), errs.IsCode(err, errs.CodeUnauthorized):
		return endpoint.ConnectError(connect.CodePermissionDenied, err)
	default:
		return s.RPCError(ctx, err)
	}
}
