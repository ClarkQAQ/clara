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
		field.Bool("conversation_files_migrated").Default(false),
		field.Bool("file_public_ids_migrated").Default(false),
		field.Bool("metadata_search_migrated").Default(false),
		field.String("billing_currency").Default(""),
	}
}
