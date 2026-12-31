package schema

import (
	chat "clara/internal/selected/chat/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type QueueOperation struct {
	ent.Schema
}

func (QueueOperation) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("queue_operations")}
}

func (QueueOperation) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("conversation_id"),
		field.String("request_id"),
		field.String("fingerprint"),
		field.String("result"),
	}
}

func (QueueOperation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", chat.Conversation.Type).Ref("queue_operations").Field("conversation_id").Unique().Required(),
	}
}

func (QueueOperation) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "request_id").Unique(),
	}
}
