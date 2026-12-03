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

type AgentTickObservation struct {
	ent.Schema
}

func (AgentTickObservation) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("agent_tick_observations")}
}

func (AgentTickObservation) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("agent_id"),
		field.String("clue_key"),
		field.JSON("sources", json.RawMessage{}),
	}
}

func (AgentTickObservation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("agent", ResidentAgent.Type).Ref("tick_observations").Field("agent_id").Unique().Required(),
	}
}

func (AgentTickObservation) Indexes() []ent.Index {
	return []ent.Index{index.Fields("agent_id", "clue_key").Unique()}
}
