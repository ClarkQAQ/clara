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

type AgentTickRun struct {
	ent.Schema
}

func (AgentTickRun) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("agent_tick_runs")}
}

func (AgentTickRun) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("key").Unique(),
		field.Int64("agent_id"),
		field.Enum("trigger").Values("scheduled", "subscription"),
		field.Enum("state").Values("running", "discarded", "committed", "failed", "interrupted"),
		field.String("reason").Default(""),
		field.String("organization_state").Default(""),
		field.Text("organization_summary").Default(""),
		field.String("organization_reason").Default(""),
		field.String("web_reason").Default(""),
		field.Int64("scheduled_at"),
		field.Int64("started_at"),
		field.Int64("finished_at").Default(0),
		field.Int("checked").Default(0),
		field.JSON("findings", json.RawMessage{}).Optional(),
		field.String("message_id").Default(""),
	}
}

func (AgentTickRun) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("agent", ResidentAgent.Type).Ref("tick_runs").Field("agent_id").Unique().Required(),
	}
}

func (AgentTickRun) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("agent_id", "id").StorageKey("agent_tick_history"),
		index.Fields("agent_id").Unique().StorageKey("agent_tick_active").Annotations(entsql.IndexWhere("state='running'")),
		index.Fields("started_at").StorageKey("agent_tick_retention"),
	}
}
