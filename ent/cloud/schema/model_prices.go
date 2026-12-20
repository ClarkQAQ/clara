package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

type ModelPrice struct {
	ent.Schema
}

func (ModelPrice) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("model_prices")}
}

func (ModelPrice) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("version"),
		field.String("model_id"),
		field.String("price"),
	}
}
