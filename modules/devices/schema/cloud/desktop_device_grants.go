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

type DesktopDeviceGrant struct {
	ent.Schema
}

func (DesktopDeviceGrant) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("desktop_device_grants")}
}

func (DesktopDeviceGrant) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").StorageKey("digest").NotEmpty(),
		field.String("user_code").Unique(),
		field.String("source_session").Optional(),
		field.Bool("denied").Default(false),
		field.Int64("expires_at"),
	}
}

func (DesktopDeviceGrant) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("session", account.Session.Type).Ref("desktop_device_grants").Field("source_session").Unique(),
	}
}

func (DesktopDeviceGrant) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("expires_at").StorageKey("desktop_device_grants_expiry"),
	}
}
