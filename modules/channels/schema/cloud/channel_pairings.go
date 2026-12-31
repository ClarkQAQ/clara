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

type ChannelPairing struct {
	ent.Schema
}

func (ChannelPairing) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("channel_pairings")}
}

func (ChannelPairing) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("platform"),
		field.String("bot_id"),
		field.String("code_hash").Sensitive().Unique(),
		field.Int64("expires_at"),
		field.Int64("used_at").Default(0),
	}
}

func (ChannelPairing) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("channel_pairings").Field("account_id").Unique().Required(),
	}
}

func (ChannelPairing) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "platform"),
		index.Fields("expires_at").Annotations(entsql.IndexWhere("used_at = 0")),
	}
}
