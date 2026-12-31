package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type DesktopDevice struct {
	ent.Schema
}

func (DesktopDevice) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("desktop_devices")}
}

func (DesktopDevice) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.String("device_id").NotEmpty(),
		field.String("name").NotEmpty(),
		field.String("custom_name").Default(""),
		field.Int64("last_seen_at"),
		field.Bytes("status_spec").Optional(),
		field.Int64("spec_sampled_at").Default(0),
		field.Bytes("status_snapshot").Optional(),
		field.Int64("status_checked_at").Default(0),
		field.Bool("enabled").Default(true),
	}
}

func (DesktopDevice) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("desktop_devices").Field("account_id").Unique().Required(),
	}
}

func (DesktopDevice) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "device_id").Unique(),
	}
}
