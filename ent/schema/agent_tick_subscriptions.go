package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type AgentTickSubscription struct {
	ent.Schema
}

func (AgentTickSubscription) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("agent_tick_subscriptions")}
}

func (AgentTickSubscription) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.Int64("agent_id"),
		field.String("target").NotEmpty(),
		field.Int64("revision").Default(1),
		field.Int64("updated_at"),
		field.Int64("last_attempt_at").Default(0),
		field.Int64("last_checked_at").Default(0),
		field.Bool("requested").Default(true),
	}
}

func (AgentTickSubscription) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("agent", ResidentAgent.Type).Ref("tick_subscriptions").Field("agent_id").Unique().Required(),
	}
}

func (AgentTickSubscription) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("agent_id", "requested", "last_attempt_at", "id").StorageKey("agent_tick_subscription_order"),
	}
}
