package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type MessageFeedback struct {
	ent.Schema
}

func (MessageFeedback) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("message_feedback"), entsql.Checks(map[string]string{"message_feedback_state_range": "feedback IN (0, 1, 2, 3)"})}
}

func (MessageFeedback) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.String("conversation_id"),
		field.String("conversation_title"),
		field.String("message_id").Optional().Nillable(),
		field.String("turn_id").Optional().Nillable(),
		field.Int64("feedback"),
		field.Text("execution_error").Default(""),
		field.Int64("created_at"),
		field.Int64("updated_at"),
	}
}

func (MessageFeedback) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("feedback_entries").Field("account_id").Unique().Required(),
		edge.To("message_feedback_snapshot_items", MessageFeedbackSnapshotItem.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (MessageFeedback) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "updated_at", "id").StorageKey("message_feedback_account").Annotations(entsql.DescColumns("updated_at", "id")),
		index.Fields("updated_at", "id").StorageKey("message_feedback_updated").Annotations(entsql.DescColumns("updated_at", "id")),
		index.Fields("message_id").Unique(),
		index.Fields("turn_id").Unique(),
	}
}
