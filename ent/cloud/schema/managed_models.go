package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

type ManagedModel struct {
	ent.Schema
}

func (ManagedModel) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("managed_models")}
}

func (ManagedModel) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("config"),
		field.Bool("active").Default(false),
		field.Int64("revision").Default(1),
		field.Int64("price_version").Default(0),
	}
}
