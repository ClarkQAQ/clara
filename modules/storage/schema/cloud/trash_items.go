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

type TrashItem struct {
	ent.Schema
}

func (TrashItem) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("trash_items")}
}

func (TrashItem) Fields() []ent.Field {
	return []ent.Field{
		field.String("account_id"),
		field.String("id").NotEmpty(),
		field.String("path"),
		field.Bool("directory"),
		field.Int64("size"),
		field.Int64("deleted_at"),
		field.Int64("expires_at"),
	}
}

func (TrashItem) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("trash_items").Field("account_id").Unique().Required(),
		edge.To("trash_files", TrashFile.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (TrashItem) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("expires_at").StorageKey("trash_items_expiry"),
	}
}
