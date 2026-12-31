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

type ContextOperation struct {
	ent.Schema
}

func (ContextOperation) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("context_operations")}
}

func (ContextOperation) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("key"),
		field.String("conversation_id"),
		field.String("turn_id").Default(""),
		field.Enum("action").Values("compress", "fold"),
		field.Enum("state").Values("running", "stopping", "completed", "failed", "stopped", "interrupted"),
		field.Int64("after_message_sequence"),
		field.Int64("started_at"),
		field.Int64("finished_at").Default(0),
	}
}

func (ContextOperation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", chat.Conversation.Type).Ref("context_operations").Field("conversation_id").Unique().Required(),
	}
}

func (ContextOperation) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id").Unique().StorageKey("context_operations_manual_active").Annotations(entsql.IndexWhere("state IN ('running', 'stopping') AND turn_id = ''")),
		index.Fields("conversation_id", "turn_id").StorageKey("context_operations_active").Annotations(entsql.IndexWhere("state IN ('running', 'stopping')")),
		index.Fields("conversation_id", "after_message_sequence", "id").StorageKey("context_operations_timeline"),
		index.Fields("key").Unique(),
	}
}
