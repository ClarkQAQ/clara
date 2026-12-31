package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ConversationFileReference records a chat's use of a stable library node.
// Node IDs survive the move to trash and may temporarily lack a live file row.
type ConversationFileReference struct{ ent.Schema }

func (ConversationFileReference) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("node_id").Positive(),
		field.String("conversation_id").NotEmpty().Immutable(),
		field.String("submission_key").Default(""),
	}
}

func (ConversationFileReference) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("conversation", Conversation.Type).Field("conversation_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ConversationFileReference) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "node_id", "submission_key").Unique(),
		index.Fields("node_id", "conversation_id"),
	}
}

// ChatFileUpload makes upload completion and retries resolve to the same node.
type ChatFileUpload struct{ ent.Schema }

func (ChatFileUpload) Fields() []ent.Field {
	return []ent.Field{
		field.String("account_id").NotEmpty().Immutable(),
		field.String("upload_key").NotEmpty(),
		field.Int64("node_id").Positive().Unique(),
	}
}

func (ChatFileUpload) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("account", account.Account.Type).Field("account_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ChatFileUpload) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id", "upload_key").Unique()}
}
