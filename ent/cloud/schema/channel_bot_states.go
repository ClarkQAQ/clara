package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

type ChannelBotState struct {
	ent.Schema
}

func (ChannelBotState) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("channel_bot_states")}
}

func (ChannelBotState) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("cursor"),
	}
}
