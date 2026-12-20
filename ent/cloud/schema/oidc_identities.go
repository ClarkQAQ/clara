package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type OIDCIdentity struct {
	ent.Schema
}

func (OIDCIdentity) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("oidc_identities")}
}

func (OIDCIdentity) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("issuer"),
		field.String("subject"),
		field.String("account_id"),
	}
}

func (OIDCIdentity) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("oidc_identities").Field("account_id").Unique().Required(),
	}
}

func (OIDCIdentity) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("issuer", "subject").Unique(),
	}
}
