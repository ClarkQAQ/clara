package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type ResidentAgent struct {
	ent.Schema
}

func (ResidentAgent) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("resident_agents")}
}

func (ResidentAgent) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("conversation_id").Unique(),
		field.String("account_id").Unique(),
		field.Bool("paused").Default(false),
	}
}

func (ResidentAgent) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("resident_agents").Field("account_id").Unique().Required(),
		edge.From("conversation", Conversation.Type).Ref("resident_agents").Field("conversation_id").Unique().Required(),
		edge.To("resident_events", ResidentEvent.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
