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

type UsageMonth struct {
	ent.Schema
}

func (UsageMonth) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("usage_months")}
}

func (UsageMonth) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.String("month"),
		field.Int64("tokens").Default(0),
	}
}

func (UsageMonth) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("usage_months").Field("account_id").Unique().Required(),
	}
}

func (UsageMonth) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "month").Unique(),
	}
}
