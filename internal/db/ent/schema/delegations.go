package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Delegation struct {
	ent.Schema
}

func (Delegation) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("delegations")}
}

func (Delegation) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("source_agent_id"),
		field.String("source_run_id"),
		field.String("call_id"),
		field.String("request_hash"),
		field.String("target_id"),
		field.String("target_title"),
		field.String("message_id"),
		field.String("turn_id").Default(""),
		field.String("status").Default("pending"),
		field.String("result").Default(""),
		field.Int64("created_at"),
		field.Int64("finished_at").Default(0),
	}
}

func (Delegation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("source_agent", Conversation.Type).Ref("delegations").Field("source_agent_id").Unique().Required(),
	}
}

func (Delegation) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("target_id", "status").StorageKey("delegations_target"),
		index.Fields("turn_id", "status").StorageKey("delegations_turn"),
		index.Fields("source_run_id", "call_id").Unique(),
		index.Fields("message_id").Unique(),
	}
}
