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

type Event struct {
	ent.Schema
}

func (Event) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("events")}
}

func (Event) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("conversation_id"),
		field.String("turn_id"),
		field.String("task_id").Optional(),
		field.String("kind"),
		field.String("body"),
		field.Int64("created_at"),
		field.Int64("after_message_sequence").Optional(),
	}
}

func (Event) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", chat.Conversation.Type).Ref("events").Field("conversation_id").Unique().Required(),
		edge.To("question_waits", QuestionWait.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Event) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "id").StorageKey("events_conversation_regenerated").Annotations(entsql.IndexWhere("kind = 'timeline.regenerated'")),
		index.Fields("conversation_id", "after_message_sequence", "id").StorageKey("events_message_position").Annotations(entsql.IndexWhere("after_message_sequence IS NOT NULL")),
		index.Fields("conversation_id", "task_id", "id").Annotations(entsql.IndexWhere("task_id IS NOT NULL")),
		index.Fields("turn_id", "id").StorageKey("events_turn"),
		index.Fields("conversation_id", "id").StorageKey("events_conversation"),
	}
}
