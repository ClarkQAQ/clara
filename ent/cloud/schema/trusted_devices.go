package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type TrustedDevice struct {
	ent.Schema
}

func (TrustedDevice) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("trusted_devices")}
}

func (TrustedDevice) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("client_id").NotEmpty(),
		field.Bool("desktop"),
		field.String("browser"),
		field.String("platform"),
		field.String("device_name"),
		field.Int64("trusted_at"),
	}
}

func (TrustedDevice) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("trusted_devices").Field("account_id").Unique().Required(),
	}
}

func (TrustedDevice) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id", "desktop", "client_id").Unique()}
}
