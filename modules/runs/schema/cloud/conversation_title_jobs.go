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

type ConversationTitleJob struct {
	ent.Schema
}

func (ConversationTitleJob) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("conversation_title_jobs"), entsql.Checks(map[string]string{"title_job_ready": "CASE WHEN turn_id IS NULL THEN message_id IS NULL ELSE message_id IS NOT NULL END"})}
}

func (ConversationTitleJob) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("conversation_id").Unique(),
		field.String("turn_id").Optional().Nillable(),
		field.Int64("message_id").Optional().Nillable(),
		field.Bool("private"),
		field.Bool("fallback_set").Default(false),
	}
}

func (ConversationTitleJob) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("message", chat.Message.Type).Ref("conversation_title_jobs").Field("message_id").Unique(),
		edge.From("turn", Run.Type).Ref("conversation_title_jobs").Field("turn_id").Unique(),
		edge.From("conversation", chat.Conversation.Type).Ref("conversation_title_jobs").Field("conversation_id").Unique().Required(),
	}
}

func (ConversationTitleJob) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("turn_id").StorageKey("conversation_title_jobs_ready").Annotations(entsql.IndexWhere("turn_id IS NOT NULL")),
	}
}
