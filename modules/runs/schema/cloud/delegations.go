package schema

import (
	"encoding/json"

	chat "clara/internal/selected/chat/schema/cloud"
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
		field.JSON("assignment", json.RawMessage{}).Optional(),
		field.String("superseded_by").Default(""),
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
		edge.From("source_agent", chat.Conversation.Type).Ref("delegations").Field("source_agent_id").Unique().Required(),
		edge.To("reports", DelegationReport.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

// Each terminal callback has a stable key even when the same turn is continued.
type DelegationReport struct {
	ent.Schema
}

func (DelegationReport) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("dispatch_id"),
		field.String("state"),
		field.String("evidence").Default(""),
		field.String("review_run").Default(""),
		field.String("review_call").Default(""),
		field.Int64("input_sequence").Default(0),
		field.JSON("deliveries", json.RawMessage{}).Optional(),
	}
}

func (DelegationReport) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("dispatch", Delegation.Type).Ref("reports").Field("dispatch_id").Unique().Required(),
	}
}

func (DelegationReport) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("dispatch_id", "state"),
		index.Fields("review_run", "review_call").Unique().Annotations(entsql.IndexWhere("review_run <> ''")),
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
