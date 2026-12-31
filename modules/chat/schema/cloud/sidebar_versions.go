package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type SidebarVersion struct {
	ent.Schema
}

func (SidebarVersion) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("sidebar_versions")}
}

func (SidebarVersion) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id").Unique(),
		field.Int64("version").Default(0),
	}
}

func (SidebarVersion) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("sidebar_versions").Field("account_id").Unique().Required(),
	}
}
