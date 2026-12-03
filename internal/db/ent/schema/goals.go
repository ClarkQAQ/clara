package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type Goal struct {
	ent.Schema
}

func (Goal) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("goals")}
}

func (Goal) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("conversation_id").Unique(),
		field.String("objective"),
		field.String("state"),
		field.String("summary").Default(""),
		field.Int64("turn_budget"),
		field.Int64("turns_used").Default(0),
		field.Int64("token_budget"),
		field.Int64("tokens_used").Default(0),
		field.String("last_turn").Default(""),
	}
}

func (Goal) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", Conversation.Type).Ref("goals").Field("conversation_id").Unique().Required(),
	}
}
