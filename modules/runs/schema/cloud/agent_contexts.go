package schema

import (
	chat "clara/internal/selected/chat/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type AgentContext struct {
	ent.Schema
}

func (AgentContext) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("agent_contexts")}
}

func (AgentContext) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("conversation_id").Unique(),
		field.Int64("version").Default(0),
		field.Bytes("history").Default([]byte("[]")),
		field.Bytes("prompt_window").Optional(),
	}
}

func (AgentContext) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", chat.Conversation.Type).Ref("agent_contexts").Field("conversation_id").Unique().Required(),
	}
}
