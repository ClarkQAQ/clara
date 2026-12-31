package chatapi

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/submission"
	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"
)

func recordConversations(ctx context.Context, client *ent.Client, account string, fields map[string]string) ([]*ent.Conversation, error) {
	matches := func(column string, path ...string) func(*sql.Selector) {
		return func(s *sql.Selector) {
			var criteria []*sql.Predicate
			for field, value := range fields {
				criteria = append(criteria, sqljson.ValueEQ(s.C(column), value, sqljson.Path(append(path, field)...)))
			}
			s.Where(sql.And(criteria...))
		}
	}
	return client.Conversation.Query().Where(inConversationWorkspace(account), conversation.KindEQ(conversation.KindOrdinary), conversation.Archived(false),
		conversation.Or(
			matches(conversation.FieldMeta, "context", "reference"),
			conversation.HasMessagesWith(matches(message.FieldKnowledgeContext)),
			conversation.HasSubmissionsWith(submission.StatusIn(submission.StatusQueued, submission.StatusSteering), matches(submission.FieldKnowledgeContext)),
		)).Order(ent.Desc(conversation.FieldUpdatedAt), ent.Asc(conversation.FieldID)).All(ctx)
}
