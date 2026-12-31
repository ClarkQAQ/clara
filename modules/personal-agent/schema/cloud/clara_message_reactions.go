package schema

import (
	chat "clara/internal/selected/chat/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ClaraMessageReaction struct {
	ent.Schema
}

func (ClaraMessageReaction) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("clara_message_reactions")}
}

func (ClaraMessageReaction) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("message_id").Unique(),
		field.String("user_emoji"),
		field.String("clara_emoji"),
		field.Int64("version"),
	}
}

func (ClaraMessageReaction) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("message", chat.Message.Type).Ref("clara_message_reactions").Field("message_id").Unique().Required(),
	}
}

func (ClaraMessageReaction) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("version").StorageKey("clara_message_reactions_version"),
	}
}
