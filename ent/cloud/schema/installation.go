package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

type Installation struct {
	ent.Schema
}

func (Installation) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("billing_currency").Default(""),
	}
}
