package server

import (
	"context"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/agent"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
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

func (s *Server) GetWorkflowInputs(ctx context.Context, req *connect.Request[v1.GetWorkflowInputsRequest]) (*connect.Response[v1.GetWorkflowInputsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result := &v1.GetWorkflowInputsResponse{}
	err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		reply, err := tx.Message.Query().Where(message.KeyEQ(req.Msg.MessageId), message.RoleEQ("assistant"),
			message.PlanProposalEQ(false), message.AttachmentIsNil(), message.BodyNEQ(""),
			message.HasConversationWith(inConversationWorkspace(account.ID))).
			Select(message.FieldConversationID, message.FieldTurnID).Only(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Run.Query().Where(run.IDEQ(reply.TurnID), run.ConversationIDEQ(reply.ConversationID),
			run.StateEQ(run.StateCompleted)).OnlyID(ctx); err != nil {
			return err
		}
		inputs, err := tx.Message.Query().Where(message.ConversationIDEQ(reply.ConversationID), message.TurnIDEQ(reply.TurnID),
			message.RoleIn("user", "channel", "clara")).Order(ent.Asc(message.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		if err := agent.RestoreComposerContent(ctx, tx.Client(), inputs); err != nil {
			return err
		}
		for _, input := range inputs {
			if text := asMessage(input).Text; strings.TrimSpace(text) != "" {
				result.Inputs = append(result.Inputs, text)
			}
		}
		return nil
	})
	return response(result, s.rpcError(ctx, err))
}

func (s *Server) SetMessageFeedback(ctx context.Context, req *connect.Request[v1.SetMessageFeedbackRequest]) (*connect.Response[v1.SetMessageFeedbackResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	feedback := msg.GetFeedback()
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

func (s *Server) ConfirmInterruptedTurn(ctx context.Context, req *connect.Request[v1.ConfirmInterruptedTurnRequest]) (*connect.Response[v1.ConfirmInterruptedTurnResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.ConfirmInterruptedAt(ctx, account.ID, req.Msg.Id, req.Msg.TurnId, req.Msg.ConfirmationSequence)
	return response(&v1.ConfirmInterruptedTurnResponse{}, s.rpcError(ctx, err))
}

func (s *Server) RetryChannelDelivery(ctx context.Context, req *connect.Request[v1.RetryChannelDeliveryRequest]) (*connect.Response[v1.RetryChannelDeliveryResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if m.BatchId == "" {
		err = s.Channels.Retry(ctx, account.ID, m.Id, m.TurnId, m.MessageId)
	} else {
		err = s.Channels.ResolveDelivery(ctx, account.ID, m.Id, m.TurnId, m.MessageId, m.BatchId, m.Revision, false)
	}
	return response(&v1.RetryChannelDeliveryResponse{}, s.deliveryActionError(ctx, m.BatchId, err))
}

func (s *Server) ConfirmChannelDelivery(ctx context.Context, req *connect.Request[v1.ConfirmChannelDeliveryRequest]) (*connect.Response[v1.ConfirmChannelDeliveryResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	err = s.Channels.ResolveDelivery(ctx, account.ID, m.Id, m.TurnId, m.MessageId, m.BatchId, m.Revision, true)
	return response(&v1.ConfirmChannelDeliveryResponse{}, s.deliveryActionError(ctx, m.BatchId, err))
}

func (s *Server) deliveryActionError(ctx context.Context, batch string, err error) error {
	if batch != "" && ent.IsNotFound(err) {
		return publicConnectError(connect.CodeAborted, "delivery_changed", "This delivery changed. Check the latest status before trying again")
	}
	return s.rpcError(ctx, err)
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
