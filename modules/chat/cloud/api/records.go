package chatapi

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/submission"
	"clara/internal/selected/chat/cloud/records"
)

func recordConversations(ctx context.Context, client *ent.Client, account string, fields map[string]string, hooks records.Hooks) ([]*ent.Conversation, error) {
	matches := []predicate.Conversation{
		records.Match(conversation.FieldMeta, fields, "context", "reference"),
		conversation.HasMessagesWith(records.Match(message.FieldKnowledgeContext, fields)),
		conversation.HasSubmissionsWith(submission.StatusIn(submission.StatusQueued, submission.StatusSteering), records.Match(submission.FieldKnowledgeContext, fields)),
	}
	if hooks.Match != nil {
		if extra := hooks.Match(account, fields); extra != nil {
			matches = append(matches, extra)
		}
	}
	return client.Conversation.Query().Where(inConversationWorkspace(account), conversation.KindEQ(conversation.KindOrdinary), conversation.Archived(false),
		conversation.Or(matches...)).Order(ent.Desc(conversation.FieldUpdatedAt), ent.Asc(conversation.FieldID)).All(ctx)
}
