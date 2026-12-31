package schema

import (
	"clara/internal/selected/channels/cloud/wire"
	chat "clara/internal/selected/chat/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type ChannelInput struct {
	ent.Schema
}

func (ChannelInput) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("channel_inputs")}
}

func (ChannelInput) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("message_id").Unique(),
		field.String("binding_id"),
		field.String("reply_key"),
		field.JSON("metadata", &wire.InboundMetadata{}).Optional(),
	}
}

func (ChannelInput) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("binding", ChannelBinding.Type).Ref("channel_inputs").Field("binding_id").Unique().Required(),
		edge.From("message", chat.Message.Type).Ref("channel_inputs").Field("message_id").Unique().Required(),
	}
}
