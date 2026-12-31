package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ShareLink struct{ ent.Schema }

func (ShareLink) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("node_id").Positive().Immutable(),
		field.String("owner_id").Immutable(),
		field.String("token_hash").Unique().Sensitive().Immutable(),
		field.Bytes("token_ciphertext").Sensitive().Immutable(),
		field.String("role"),
		field.Int64("expires_at").NonNegative().Default(0),
		field.Int64("max_accounts").NonNegative().Default(0),
		field.Int64("used_accounts").NonNegative().Default(0),
		field.Bool("revoked").Default(false),
	}
}

func (ShareLink) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("owner", account.Account.Type).Field("owner_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ShareLink) Indexes() []ent.Index {
	return []ent.Index{index.Fields("node_id", "id")}
}

type ShareLinkClaim struct{ ent.Schema }

func (ShareLinkClaim) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("link_id").Immutable(),
		field.String("account_id").Immutable(),
	}
}

func (ShareLinkClaim) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("link", ShareLink.Type).Field("link_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ShareLinkClaim) Indexes() []ent.Index {
	return []ent.Index{index.Fields("link_id", "account_id").Unique()}
}

type ShareLinkRemoval struct{ ent.Schema }

func (ShareLinkRemoval) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("node_id").Positive().Immutable(),
		field.String("account_id").Immutable(),
		field.Int64("through_link_id"),
	}
}

func (ShareLinkRemoval) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("through_link", ShareLink.Type).Field("through_link_id").Unique().Required().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ShareLinkRemoval) Indexes() []ent.Index {
	return []ent.Index{index.Fields("node_id", "account_id").Unique()}
}
