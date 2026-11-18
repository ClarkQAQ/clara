package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type LoginGrant struct {
	ent.Schema
}

func (LoginGrant) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("login_grants")}
}

func (LoginGrant) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").StorageKey("digest").NotEmpty(),
		field.String("source_session"),
		field.String("target_id"),
		field.Int64("expires_at"),
	}
}

func (LoginGrant) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("target_account", Account.Type).Ref("login_grants").Field("target_id").Unique().Required(),
		edge.From("session", Session.Type).Ref("login_grants").Field("source_session").Unique().Required(),
	}
}

func (LoginGrant) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("expires_at").StorageKey("login_grants_expiry"),
	}
}
