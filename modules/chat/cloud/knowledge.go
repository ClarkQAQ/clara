package conversation

import (
	"context"

	ent "clara/ent/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
)

func (s *Service) validateSubmissionKnowledge(ctx context.Context, client *ent.Client, chat *ent.Conversation, in SubmitInput) error {
	if err := s.References.ValidateKnowledgeReferences(ctx, client, chat.AccountID, in.KnowledgeReferences); err != nil {
		return err
	}
	if in.KnowledgeContext != nil && in.KnowledgeContext.Record != "" {
		_, _, err := in.KnowledgeContext.ResolveRecord(ctx, client, chat.AccountID)
		return err
	}
	if in.KnowledgeContext != nil && in.KnowledgeContext.PageID != "" && !chatlog.KnowledgeReferenceWellFormed(*in.KnowledgeContext) {
		return host.ErrInvalid
	}
	return nil
}
