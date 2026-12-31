package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	chat "clara/internal/selected/chat/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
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
		field.Int64("tick_next_at").Default(0),
		field.Int64("tick_schedule_base").Default(0),
		field.Int64("tick_last_finished_at").Default(0),
		field.Int64("tick_local_sequence").Default(0),
		field.Int64("tick_regular_at").Default(0),
	}
}

func (ResidentAgent) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("resident_agents").Field("account_id").Unique().Required(),
		edge.From("conversation", chat.Conversation.Type).Ref("resident_agents").Field("conversation_id").Unique().Required(),
		edge.To("resident_events", ResidentEvent.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tick_runs", AgentTickRun.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tick_subscriptions", AgentTickSubscription.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ResidentAgent) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tick_next_at", "id").StorageKey("resident_tick_schedule")}
}
