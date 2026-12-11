package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type AuditEntry struct {
	ent.Schema
}

func (AuditEntry) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("audit_entries")}
}

func (AuditEntry) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("actor_id"),
		field.String("identity_id"),
		field.String("action"),
		field.String("target_id"),
		field.Int64("created_at"),
		field.JSON("before_json", json.RawMessage{}).Optional(),
		field.JSON("after_json", json.RawMessage{}).Optional(),
		field.JSON("details_json", json.RawMessage{}).Optional(),
		field.String("actor_name").Default(""),
		field.String("identity_name").Default(""),
		field.String("target_name").Default(""),
		field.String("client_type").Default(""),
		field.String("browser").Default(""),
		field.String("platform").Default(""),
		field.String("device_name").Default(""),
	}
}

func (AuditEntry) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at", "id").StorageKey("audit_time").Annotations(entsql.DescColumns("created_at", "sequence")),
		index.Fields("target_id", "created_at", "id").StorageKey("audit_target_time").
			Annotations(entsql.DescColumns("created_at", "sequence")),
	}
}
