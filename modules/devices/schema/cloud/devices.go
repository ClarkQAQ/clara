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

type Device struct {
	ent.Schema
}

func (Device) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("devices")}
}

func (Device) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.String("alias"),
		field.String("address"),
		field.String("username"),
		field.String("fingerprint"),
		field.String("key_id").Default(""),
		field.String("jump_alias").Default(""),
		field.Bool("enabled").Default(true),
		field.Int64("checked_at").Default(0),
		field.Int64("last_seen_at").Default(0),
		field.Bytes("status_spec").Optional(),
		field.Int64("spec_sampled_at").Default(0),
		field.Bytes("status_snapshot").Optional(),
		field.Int64("status_checked_at").Default(0),
		field.Bool("connected").Default(false),
		field.String("probe_failure").Default(""),
		field.String("probe_failure_alias").Default(""),
		field.Int64("revision").Default(0),
	}
}

func (Device) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("devices").Field("account_id").Unique().Required(),
	}
}

func (Device) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "alias").Unique(),
	}
}
