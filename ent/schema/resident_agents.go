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
		field.Int64("tick_context_version").Default(0),
		field.JSON("tick_findings", json.RawMessage{}).Optional(),
		field.Text("tick_memory").Default(""),
	}
}

func (ResidentAgent) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("resident_agents").Field("account_id").Unique().Required(),
		edge.From("conversation", Conversation.Type).Ref("resident_agents").Field("conversation_id").Unique().Required(),
		edge.To("resident_events", ResidentEvent.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tick_runs", AgentTickRun.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tick_subscriptions", AgentTickSubscription.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tick_observations", AgentTickObservation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ResidentAgent) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tick_next_at", "id").StorageKey("resident_tick_schedule")}
}
