package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ResidentEvent struct {
	ent.Schema
}

func (ResidentEvent) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("resident_events")}
}

func (ResidentEvent) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("key"),
		field.Int64("agent_id"),
		field.String("run_id"),
		field.String("kind"),
		field.String("message_id").Default(""),
		field.String("body").Default(""),
		field.Bool("delivered").Default(false),
		field.Int64("created_at"),
	}
}

func (ResidentEvent) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("agent", ResidentAgent.Type).Ref("resident_events").Field("agent_id").Unique().Required(),
	}
}

func (ResidentEvent) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("run_id", "delivered", "kind").StorageKey("resident_events_run"),
		index.Fields("agent_id", "delivered", "id").StorageKey("resident_inbox"),
		index.Fields("key").Unique(),
	}
}
