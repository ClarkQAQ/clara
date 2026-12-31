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

type ChannelBinding struct {
	ent.Schema
}

func (ChannelBinding) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("channel_bindings")}
}

func (ChannelBinding) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.Enum("platform").Values("telegram", "wechat"),
		field.String("peer"),
		field.String("bot_id").Default(""),
		field.Bytes("credential").Sensitive(),
		field.String("credential_hash"),
		field.Bool("enabled"),
		field.Int64("transfer_timeout_ns").Default(0),
		field.String("cursor").Default(""),
	}
}

func (ChannelBinding) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("channel_bindings").Field("account_id").Unique().Required(),
		edge.To("channel_inputs", ChannelInput.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ChannelBinding) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("platform", "credential_hash").Unique(),
		index.Fields("platform", "bot_id", "peer").Unique().Annotations(entsql.IndexWhere("bot_id <> ''")),
	}
}
