package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

type ModelChannel struct {
	ent.Schema
}

func (ModelChannel) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("model_channels")}
}

func (ModelChannel) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("config"),
		field.Bytes("credentials").Optional().Sensitive(),
	}
}
