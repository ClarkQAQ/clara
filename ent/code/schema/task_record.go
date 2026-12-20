package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type TaskRecord struct{ ent.Schema }

func (TaskRecord) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("turn_id"),
		field.String("task_id"),
		field.String("body"),
	}
}

func (TaskRecord) Edges() []ent.Edge {
	return []ent.Edge{edge.To("turn", Turn.Type).Field("turn_id").Unique().Required().Annotations(entsql.OnDelete(entsql.Cascade))}
}

func (TaskRecord) Indexes() []ent.Index {
	return []ent.Index{index.Fields("task_id", "id"), index.Fields("turn_id")}
}
