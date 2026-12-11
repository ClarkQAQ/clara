package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type LibraryBookmark struct{ ent.Schema }

func (LibraryBookmark) Fields() []ent.Field {
	return []ent.Field{
		field.String("account_id").Immutable(),
		field.Int64("node_id").Immutable(),
		field.Bool("favorite").Default(false),
		field.Int64("opened_at").Default(0),
	}
}

func (LibraryBookmark) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("account", Account.Type).Field("account_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (LibraryBookmark) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "node_id").Unique(),
		index.Fields("account_id", "favorite", "node_id"),
		index.Fields("account_id", "opened_at"),
	}
}
