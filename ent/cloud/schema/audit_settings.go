package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

type AuditSetting struct {
	ent.Schema
}

func (AuditSetting) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("audit_settings"), entsql.Checks(map[string]string{"audit_singleton": "singleton = 1"})}
}

func (AuditSetting) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("singleton"),
		field.Int64("days").Default(90),
	}
}
