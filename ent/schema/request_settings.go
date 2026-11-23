package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

type RequestSetting struct {
	ent.Schema
}

func (RequestSetting) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("request_settings"), entsql.Checks(map[string]string{"request_singleton": "singleton = 1"})}
}

func (RequestSetting) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("singleton"),
		field.Int64("days").Default(30),
		field.Int64("max_entries").Default(100000),
		field.Int64("cursor_floor").Default(0),
		field.Int64("completed_count").Default(0),
		field.Bool("record_bodies").Default(true),
		field.Int64("body_limit_bytes").Default(2 << 20),
	}
}
