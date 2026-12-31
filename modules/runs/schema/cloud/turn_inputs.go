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

type TurnInput struct {
	ent.Schema
}

func (TurnInput) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("turn_inputs")}
}

func (TurnInput) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("turn_id"),
		field.Int64("message_id"),
		field.Bool("delivered").Default(false),
	}
}

func (TurnInput) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("run", Run.Type).Ref("turn_inputs").Field("turn_id").Unique().Required(),
		edge.From("message", chat.Message.Type).Ref("turn_inputs").Field("message_id").Unique().Required(),
	}
}

func (TurnInput) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("turn_id", "message_id").Unique(),
	}
}
