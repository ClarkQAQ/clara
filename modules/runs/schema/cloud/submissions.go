package schema

import (
	"encoding/json"

	"clara/internal/selected/chat/cloud/composer"
	chat "clara/internal/selected/chat/schema/cloud"
	"clara/pkg/tool/question"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Submission struct {
	ent.Schema
}

func (Submission) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("submissions")}
}

func (Submission) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("key"),
		field.String("conversation_id"),
		field.String("turn_id").Default(""),
		field.String("role").Default("user"),
		field.String("body"),
		field.String("reply_to").Default(""),
		field.JSON("attachments", json.RawMessage{}).Default(json.RawMessage("[]")),
		field.String("draft").Default(""),
		field.JSON("composer_content", &composer.Content{}).Optional(),
		field.JSON("skills", json.RawMessage{}).Default(json.RawMessage("[]")),
		field.JSON("knowledge_references", json.RawMessage{}).Optional().Default(json.RawMessage("[]")),
		field.JSON("knowledge_context", json.RawMessage{}).Optional().Default(json.RawMessage("{}")),
		field.Enum("mode").Values("steer", "queue"),
		field.Enum("status").Values("queued", "steering", "delivered", "removed", "pending_edit", "applied_edit", "returned"),
		field.String("edit_source_turn_id").Default(""),
		field.String("edit_result_turn_id").Default(""),
		field.String("fingerprint").Default(""),
		field.String("model_alias").Default(""),
		field.String("reasoning_effort").Default(""),
		field.String("runtime_mode").Default(""),
		field.Bool("plan_mode").Default(false),
		field.Int64("created_at"),
		field.String("source_agent_id").Default(""),
		field.String("source_name").Default(""),
		field.String("question_quote").Default(""),
		field.JSON("question_replies", question.Replies{}).Optional(),
		field.String("question_turn_id").Default(""),
	}
}

func (Submission) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", chat.Conversation.Type).Ref("submissions").Field("conversation_id").Unique().Required(),
	}
}

func (Submission) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "status", "id").StorageKey("submissions_pending"),
		index.Fields("status", "id").StorageKey("submissions_status_sequence"),
		index.Fields("key").Unique(),
	}
}
