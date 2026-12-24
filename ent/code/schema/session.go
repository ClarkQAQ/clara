package schema

import (
	"clara/pkg/appwire"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Session struct {
	ent.Schema
}

func (Session) Fields() []ent.Field {
	return []ent.Field{
		field.String("id"),
		field.String("project"),
		field.String("cwd"),
		field.String("updated_key"),
		field.Bytes("metadata"),
		field.Bytes("checkpoint"),
		field.JSON("model_changes", []appwire.ModelChange{}).Optional(),
	}
}

func (Session) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("turns", Turn.Type).Through("session_turns", SessionTurn.Type),
	}
}

func (Session) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("updated_key", "id").StorageKey("sessions_updated").Annotations(entsql.DescColumns("updated_key")),
		index.Fields("project", "updated_key", "id").StorageKey("sessions_project_updated").Annotations(entsql.DescColumns("updated_key")),
		index.Fields("cwd", "updated_key", "id").StorageKey("sessions_cwd_updated").Annotations(entsql.DescColumns("updated_key")),
	}
}
