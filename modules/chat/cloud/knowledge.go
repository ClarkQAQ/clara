package conversation

import (
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
)

func (s *Service) validateSubmissionKnowledge(ctx context.Context, client *ent.Client, chat *ent.Conversation, in SubmitInput) error {
	if err := s.References.ValidateKnowledgeReferences(ctx, client, chat.AccountID, in.KnowledgeReferences); err != nil {
		return err
	}
	if in.KnowledgeContext != nil && in.KnowledgeContext.PageID != "" && !chatlog.KnowledgeReferenceWellFormed(*in.KnowledgeContext) {
		return host.ErrInvalid
	}
	return nil
}

func authorizeRecord(ctx context.Context, client *ent.Client, account string, ref *chatlog.KnowledgeReference) (map[string]string, error) {
	if ref == nil || ref.Record == "" {
		return nil, nil
	}
	fields, _, err := ref.ResolveRecord(ctx, client, account)
	return fields, err
}

func authorizeFrozenRecord(ctx context.Context, client *ent.Client, account string, raw json.RawMessage) error {
	ref, err := chatlog.DecodeKnowledgeContext(raw)
	if err != nil {
		return err
	}
	_, err = authorizeRecord(ctx, client, account, ref)
	return err
}

func linkRecord(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, item *ent.Submission, fields map[string]string) error {
	if fields == nil || chat.Temporary || chat.Kind != conversation.KindOrdinary {
		return nil
	}
	if link := chatlog.RecordHooks(fields).Link; link != nil {
		return link(ctx, tx, chat, item, fields)
	}
	return nil
}
