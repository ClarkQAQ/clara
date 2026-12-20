package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type SessionTurn struct {
	ent.Schema
}

func (SessionTurn) Annotations() []schema.Annotation {
	return []schema.Annotation{field.ID("session_id", "turn_id"), entsql.Check("position >= 0")}
}

func (SessionTurn) Fields() []ent.Field {
	return []ent.Field{
		field.String("session_id"),
		field.Int("position"),
		field.String("turn_id"),
	}
}

func (SessionTurn) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("session", Session.Type).Field("session_id").Unique().Required(),
		edge.To("turn", Turn.Type).Field("turn_id").Unique().Required(),
	}
}

func (SessionTurn) Indexes() []ent.Index {
	return []ent.Index{index.Fields("session_id", "position").Unique()}
}
