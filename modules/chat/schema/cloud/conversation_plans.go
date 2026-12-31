package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ConversationPlan struct {
	ent.Schema
}

func (ConversationPlan) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("conversation_plans")}
}

func (ConversationPlan) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("conversation_id"),
		field.String("markdown").NotEmpty(),
		field.String("state"),
		field.String("turn_id").Default(""),
		field.String("summary").Default(""),
		field.Int64("duration_ms").Optional().Nillable(),
		field.Int64("running_since").Default(0),
		field.JSON("checklist", json.RawMessage{}).Optional(),
		field.Int64("created_at"),
	}
}

func (ConversationPlan) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", Conversation.Type).Ref("plans").Field("conversation_id").Unique().Required(),
	}
}

func (ConversationPlan) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "created_at"),
		index.Fields("conversation_id").Unique().StorageKey("pending_conversation_plan").Annotations(entsql.IndexWhere("state = 'pending'")),
		index.Fields("conversation_id").Unique().StorageKey("active_conversation_plan").Annotations(entsql.IndexWhere("state IN ('running', 'paused', 'blocked')")),
	}
}
