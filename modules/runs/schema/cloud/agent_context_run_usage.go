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

type AgentContextRunUsage struct {
	ent.Schema
}

func (AgentContextRunUsage) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("agent_context_run_usage")}
}

func (AgentContextRunUsage) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("conversation_id"),
		field.String("run_id"),
		field.Int64("calls"),
		field.Int64("reported_calls"),
		field.Int64("input_tokens"),
		field.Int64("output_tokens"),
		field.Int64("total_tokens"),
		field.Int64("cache_read_tokens"),
		field.Int64("cache_reported_calls"),
	}
}

func (AgentContextRunUsage) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", chat.Conversation.Type).Ref("run_usage").Field("conversation_id").Unique().Required(),
		edge.From("run", Run.Type).Ref("context_usage").Field("run_id").Unique().Required(),
	}
}

func (AgentContextRunUsage) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "run_id").Unique(),
	}
}
