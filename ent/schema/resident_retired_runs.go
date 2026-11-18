package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type ResidentRetiredRun struct {
	ent.Schema
}

func (ResidentRetiredRun) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("resident_retired_runs")}
}

func (ResidentRetiredRun) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("run_id").Unique(),
		field.Enum("reason").Values("plan", "goal"),
	}
}

func (ResidentRetiredRun) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("run", Run.Type).Ref("resident_retired_runs").Field("run_id").Unique().Required(),
	}
}
