package server

import (
	"clara/internal/agent"
	"clara/internal/db/ent"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
	"context"
)

func (s *Server) SaveTemporaryConversation(ctx context.Context, req *connect.Request[v1.SaveTemporaryConversationRequest]) (*connect.Response[v1.SaveTemporaryConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Agents.SaveTemporaryConversation(ctx, account.ID, req.Msg.Id)
	return response(&v1.SaveTemporaryConversationResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
}

func (s *Server) DiscardTemporaryConversation(ctx context.Context, req *connect.Request[v1.DiscardTemporaryConversationRequest]) (*connect.Response[v1.DiscardTemporaryConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.DiscardTemporaryConversation(ctx, account.ID, req.Msg.Id)
	return response(&v1.DiscardTemporaryConversationResponse{}, s.rpcError(ctx, err))
}

func (s *Server) BranchConversation(ctx context.Context, req *connect.Request[v1.BranchConversationRequest]) (*connect.Response[v1.BranchConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	item, err := s.Agents.BranchWithTitlePrefix(ctx, account.ID, req.Msg.Id, req.Msg.Title, req.Msg.MessageId, req.Msg.TitlePrefix)
	return response(&v1.BranchConversationResponse{Conversation: asConversation(item)}, s.rpcError(ctx, err))
}

func (s *Server) RegenerateReply(ctx context.Context, req *connect.Request[v1.RegenerateReplyRequest]) (*connect.Response[v1.RegenerateReplyResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	var edit *agent.TurnInputEdit
	if msg.Edit != nil {
		edit = &agent.TurnInputEdit{MessageID: msg.Edit.MessageId, Text: msg.Edit.Text, RequestID: msg.Edit.RequestId, ComposerContent: composerContent(msg.Edit.ComposerContent)}
	}
	turn, err := s.Agents.Regenerate(ctx, account.ID, msg.Id, msg.GetTurnId(), msg.GetMessageId(), asModelSelection(msg.ModelSelection), edit)
	return response(&v1.RegenerateReplyResponse{TurnId: turn, EditPending: err == nil && edit != nil && turn == ""}, s.rpcError(ctx, err))
}

func (s *Server) ContinueTurn(ctx context.Context, req *connect.Request[v1.ContinueTurnRequest]) (*connect.Response[v1.ContinueTurnResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	err = s.Agents.ContinueTurn(ctx, account.ID, msg.Id, msg.TurnId, msg.FailureSequence, asModelSelection(msg.ModelSelection))
	return response(&v1.ContinueTurnResponse{TurnId: msg.TurnId}, s.rpcError(ctx, err))
}

func (s *Server) CompressConversation(ctx context.Context, req *connect.Request[v1.CompressConversationRequest]) (*connect.Response[v1.CompressConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.Compress(ctx, account.ID, req.Msg.Id)
	return response(&v1.CompressConversationResponse{}, s.rpcError(ctx, err))
}

func (s *Server) SetPlanMode(ctx context.Context, req *connect.Request[v1.SetPlanModeRequest]) (*connect.Response[v1.SetPlanModeResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.SetPlanMode(ctx, account.ID, req.Msg.Id, req.Msg.Enabled)
	return response(&v1.SetPlanModeResponse{}, s.rpcError(ctx, err))
}

func (s *Server) ApprovePlan(ctx context.Context, req *connect.Request[v1.ApprovePlanRequest]) (*connect.Response[v1.ApprovePlanResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	turn, err := s.Agents.ApprovePlanWithDisplayText(ctx, account.ID, msg.Id, msg.MessageId, msg.DisplayText, asModelSelection(msg.ModelSelection))
	return response(&v1.ApprovePlanResponse{TurnId: turn}, s.rpcError(ctx, err))
}

func asConversationPlan(value *ent.ConversationPlan) *v1.ConversationPlan {
	if value == nil {
		return nil
	}
	return &v1.ConversationPlan{Id: value.ID, State: value.State, TurnId: value.TurnID, Summary: value.Summary}
}

func (s *Server) ControlPlan(ctx context.Context, req *connect.Request[v1.ControlPlanRequest]) (*connect.Response[v1.ControlPlanResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	plan, turn, err := s.Agents.ControlPlan(ctx, account.ID, msg.Id, msg.PlanId, msg.Action)
	return response(&v1.ControlPlanResponse{Plan: asConversationPlan(plan), TurnId: turn}, s.rpcError(ctx, err))
}

func (s *Server) SetMessageFeedback(ctx context.Context, req *connect.Request[v1.SetMessageFeedbackRequest]) (*connect.Response[v1.SetMessageFeedbackResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	feedback := msg.GetFeedback()
	if msg.Feedback == nil && msg.Disliked {
		feedback = v1.MessageFeedback_MESSAGE_FEEDBACK_NEGATIVE
	}
	if !validMessageFeedback(feedback) {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	revision, err := s.Agents.SetMessageFeedback(ctx, account.ID, msg.Id, msg.MessageId, int64(feedback))
	return response(&v1.SetMessageFeedbackResponse{Feedback: feedback, FeedbackRevision: revision}, s.rpcError(ctx, err))
}

func (s *Server) GetToolCallDetails(ctx context.Context, req *connect.Request[v1.GetToolCallDetailsRequest]) (*connect.Response[v1.GetToolCallDetailsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input, output, err := s.Agents.ToolCallDetails(ctx, account.ID, req.Msg.Id, req.Msg.CallSequence)
	return response(&v1.GetToolCallDetailsResponse{
		Input: input.Detail, Output: output.Detail, Status: output.Status,
		InputTruncated: input.Clipped, OutputTruncated: output.Clipped,
	}, s.rpcError(ctx, err))
}

func asGoal(value agent.Goal) *v1.Goal {
	return &v1.Goal{Id: value.ID, Objective: value.Objective, State: value.State, Summary: value.Summary, TurnBudget: value.TurnBudget,
		TurnsUsed: value.TurnsUsed, TokenBudget: value.TokenBudget, TokensUsed: value.TokensUsed}
}

func (s *Server) GetGoal(ctx context.Context, req *connect.Request[v1.GetGoalRequest]) (*connect.Response[v1.GetGoalResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Agents.Goal(ctx, account.ID, req.Msg.Id)
	if ent.IsNotFound(err) {
		conversation, lookupErr := s.Agents.Get(ctx, account.ID, req.Msg.Id)
		if lookupErr != nil && !ent.IsNotFound(lookupErr) {
			return nil, s.rpcError(ctx, lookupErr)
		}
		if conversation != nil && conversation.Kind == "clara" {
			return nil, s.rpcError(ctx, agent.ErrNotOrdinary)
		}
		return connect.NewResponse(&v1.GetGoalResponse{}), nil
	}
	return response(&v1.GetGoalResponse{Goal: asGoal(value)}, s.rpcError(ctx, err))
}

func (s *Server) SetGoal(ctx context.Context, req *connect.Request[v1.SetGoalRequest]) (*connect.Response[v1.SetGoalResponse], error) {
	if _, err := s.account(ctx, req.Header()); err != nil {
		return nil, err
	}
	return nil, connectError(connect.CodeFailedPrecondition, agent.ErrGoalDisabled)
}

func (s *Server) ConfirmInterruptedTurn(ctx context.Context, req *connect.Request[v1.ConfirmInterruptedTurnRequest]) (*connect.Response[v1.ConfirmInterruptedTurnResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.ConfirmInterrupted(ctx, account.ID, req.Msg.Id, req.Msg.TurnId)
	return response(&v1.ConfirmInterruptedTurnResponse{}, s.rpcError(ctx, err))
}

func (s *Server) RetryChannelDelivery(ctx context.Context, req *connect.Request[v1.RetryChannelDeliveryRequest]) (*connect.Response[v1.RetryChannelDeliveryResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Channels.Retry(ctx, account.ID, req.Msg.Id, req.Msg.TurnId, req.Msg.MessageId)
	return response(&v1.RetryChannelDeliveryResponse{}, s.rpcError(ctx, err))
}

func (s *Server) SetConversationPresentation(ctx context.Context, req *connect.Request[v1.SetConversationPresentationRequest]) (*connect.Response[v1.SetConversationPresentationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	item, err := s.Agents.SetPresentation(ctx, account.ID, msg.Id, agent.Presentation{Title: msg.Title, Color: msg.Color, Pinned: msg.Pinned, ModelAlias: msg.ModelAlias, Effort: msg.ReasoningEffort, RuntimeMode: msg.RuntimeMode, AvatarPath: msg.AvatarPath})
	return response(&v1.SetConversationPresentationResponse{Conversation: asConversation(item)}, s.rpcError(ctx, err))
}

func (s *Server) ControlClara(ctx context.Context, req *connect.Request[v1.ControlClaraRequest]) (*connect.Response[v1.ControlClaraResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	action := map[v1.ClaraAction]string{
		v1.ClaraAction_CLARA_ACTION_PAUSE:          "pause",
		v1.ClaraAction_CLARA_ACTION_RESTART:        "restart",
		v1.ClaraAction_CLARA_ACTION_RESET:          "reset",
		v1.ClaraAction_CLARA_ACTION_CLEAR_MESSAGES: "clear_messages",
	}[req.Msg.Action]
	item, err := s.Agents.ControlClara(ctx, account.ID, req.Msg.Id, action)
	return response(&v1.ControlClaraResponse{Conversation: asConversation(item)}, s.rpcError(ctx, err))
}
