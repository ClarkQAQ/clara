package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type AutomationMessage struct {
	ent.Schema
}

func (AutomationMessage) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("automation_messages")}
}

func (AutomationMessage) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("run_id").Unique(),
		field.String("automation_id"),
		field.String("source_key"),
		field.String("sender"),
		field.String("subject"),
		field.String("body"),
		field.String("body_status"),
		field.String("raw_json"),
		field.String("topic").Default(""),
		field.Int64("read_at").Default(0),
		field.Bool("read_by_clara").Optional().Nillable(),
		field.Int64("deleted_at").Default(0),
		field.Bytes("payload_digest").Default([]byte{}),
	}
}

func (AutomationMessage) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("automation", Automation.Type).Ref("automation_messages").Field("automation_id").Unique().Required(),
		edge.From("run", AutomationRun.Type).Ref("automation_messages").Field("run_id").Unique().Required(),
	}
}

func (AutomationMessage) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("automation_id", "id").StorageKey("automation_message_order").Annotations(entsql.IndexWhere("deleted_at=0"), entsql.DescColumns("sequence")),
		index.Fields("automation_id", "source_key").Unique(),
	}
}
