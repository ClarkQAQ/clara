package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

type RequestChange struct {
	ent.Schema
}

func (RequestChange) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("request_changes")}
}

func (RequestChange) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("cursor"),
		field.Int64("request_sequence"),
	}
}
