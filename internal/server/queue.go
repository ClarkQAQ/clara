package server

import (
	"context"

	chats "clara/internal/agent/conversation"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/pkg/tool/question"
	"connectrpc.com/connect"
)

func asQueuedMessage(item *chats.Submission) *v1.QueuedMessage {
	if item == nil {
		return nil
	}
	result := &v1.QueuedMessage{Id: item.ID, Mode: item.Mode, SubmissionSequence: item.Sequence, Text: item.Text, ReplyTo: item.ReplyTo, Draft: item.Draft, CreatedAt: item.CreatedAt, Role: item.Role, QuestionQuote: item.QuestionQuote, QuestionReplies: asQuestionReplies(item.QuestionReplies)}
	result.KnowledgeReferences = asKnowledgeReferences(item.KnowledgeReferences)
	result.ComposerContent = asComposerContent(item.ComposerContent)
	result.KnowledgeContext = asKnowledgeContext(item.KnowledgeContext)
	if item.SourceAgentID != "" {
		result.Source = &v1.MessageSource{AgentId: item.SourceAgentID, Name: item.SourceName}
	}
	for _, file := range item.Attachments {
		result.Attachments = append(result.Attachments, asFileAttachment(&file))
	}
	for _, skill := range item.Skills {
		result.Skills = append(result.Skills, &v1.ComposerSkill{Name: skill.Name, Path: skill.Path})
	}
	return result
}
func asQueue(q chats.Queue) *v1.MessageQueue {
	result := &v1.MessageQueue{Returned: q.Returned, Paused: q.Paused, Version: q.Version}
	for _, item := range q.Messages {
		result.Messages = append(result.Messages, asQueuedMessage(&item))
	}
	return result
}
func (s *Server) GetMessageQueue(ctx context.Context, req *connect.Request[v1.GetMessageQueueRequest]) (*connect.Response[v1.GetMessageQueueResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	q, err := s.Agents.Conversations.MessageQueue(ctx, account.ID, req.Msg.Id)
	return response(&v1.GetMessageQueueResponse{Queue: asQueue(q)}, s.rpcError(ctx, err))
}
func (s *Server) UpdateMessageQueue(ctx context.Context, req *connect.Request[v1.UpdateMessageQueueRequest]) (*connect.Response[v1.UpdateMessageQueueResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	result, err := s.Agents.Conversations.ChangeQueue(ctx, account.ID, msg.Id, msg.MessageId, msg.Action, msg.Version, msg.RequestId)
	out := &v1.UpdateMessageQueueResponse{Queue: asQueue(result.Queue), Withdrawn: asQueuedMessage(result.Withdrawn)}
	for i := range result.Returned {
		out.Returned = append(out.Returned, asQueuedMessage(&result.Returned[i]))
	}
	return response(out, s.rpcError(ctx, err))
}

func asQuestionReplies(replies question.Replies) []*v1.QuestionReply {
	var result []*v1.QuestionReply
	for _, r := range replies {
		result = append(result, &v1.QuestionReply{QuestionItemId: r.QuestionItemID, Question: r.Question, Answer: r.Answer})
	}
	return result
}
