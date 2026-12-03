package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type Turn struct {
	ent.Schema
}

func (Turn) Fields() []ent.Field {
	return []ent.Field{
		field.String("id"),
		field.Bytes("before_messages"),
		field.Bytes("transcript").Optional(),
	}
}

func (Turn) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("sessions", Session.Type).Ref("turns"),
	}
}
