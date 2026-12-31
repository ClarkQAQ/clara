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

type QuestionWait struct {
	ent.Schema
}

func (QuestionWait) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("question_waits")}
}

func (QuestionWait) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("event_sequence").Unique(),
		field.String("turn_id"),
		field.String("conversation_id"),
		field.String("call_id"),
		field.Int64("deadline_ms").Default(0), // Legacy timed requests.
		field.Bool("asynchronous").Default(false),
		field.Int64("resolved_at").Default(0),
		field.String("answers").Default("{}"),
	}
}

func (QuestionWait) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", chat.Conversation.Type).Ref("question_waits").Field("conversation_id").Unique().Required(),
		edge.From("event", Event.Type).Ref("question_waits").Field("event_sequence").Unique().Required(),
	}
}

func (QuestionWait) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "event_sequence").StorageKey("question_waits_pending").Annotations(entsql.IndexWhere("resolved_at = 0")),
		index.Fields("turn_id", "call_id").Unique(),
	}
}
