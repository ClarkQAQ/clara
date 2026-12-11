package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type AssetChange struct{ ent.Schema }

func (AssetChange) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("owner_id").Immutable(),
		field.Int64("resource_id").Positive().Immutable(),
		field.String("public_id").Default(""),
		field.String("kind").Immutable(),
		field.String("actor_id").Immutable(),
		field.String("actor_name").Immutable(),
		field.String("operation").Immutable(),
		field.JSON("paths", []string{}).Immutable(),
		field.JSON("previous_paths", []string{}).Immutable(),
		field.Int64("created_at").Immutable(),
	}
}

func (AssetChange) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("owner", Account.Type).Field("owner_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (AssetChange) Indexes() []ent.Index {
	return []ent.Index{index.Fields("resource_id", "id"), index.Fields("public_id", "id")}
}
