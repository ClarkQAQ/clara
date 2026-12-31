package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type StorageGrant struct{ ent.Schema }

func (StorageGrant) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("node_id").Positive().Immutable(),
		field.String("owner_id").Immutable(),
		field.String("account_id").Immutable(),
		field.String("role"),
		field.Int64("created_at").Immutable(),
		field.Int64("joined_at").Default(0),
		field.Int64("joined_sequence").Default(0),
	}
}

func (StorageGrant) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("owner", account.Account.Type).Field("owner_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("recipient", account.Account.Type).Field("account_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (StorageGrant) Indexes() []ent.Index {
	return []ent.Index{index.Fields("node_id", "account_id").Unique(), index.Fields("account_id", "joined_at", "node_id")}
}

type StorageTerm struct{ ent.Schema }

func (StorageTerm) Fields() []ent.Field {
	return []ent.Field{field.Int64("node_id").Positive().Immutable(), field.String("term").NotEmpty().MaxLen(128), field.Int("weight").Positive()}
}

func (StorageTerm) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("node", File.Type).Field("node_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (StorageTerm) Indexes() []ent.Index {
	return []ent.Index{index.Fields("node_id", "term").Unique(), index.Fields("term", "node_id")}
}

type StorageChange struct{ ent.Schema }

func (StorageChange) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id").Immutable(),
		field.String("scope").Immutable(),
		field.String("operation").Immutable(),
		field.Int64("node_id").Immutable(),
		field.String("public_id").Default(""),
		field.Bytes("path").Immutable(),
		field.Bytes("previous_path").Optional().Immutable(),
		field.String("revision").Default("").Immutable(),
		field.Int64("meta_revision").Default(0).Immutable(),
		field.Int64("created_at").Immutable(),
	}
}

func (StorageChange) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("account", account.Account.Type).Field("account_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (StorageChange) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id", "scope", "id"), index.Fields("created_at")}
}
