package schema

import (
	"encoding/json"

	"clara/internal/channel/wire"
	"clara/internal/composer"
	"clara/pkg/tool/question"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Message struct {
	ent.Schema
}

func (Message) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("messages"), entsql.Checks(map[string]string{"message_feedback_range": "feedback IN (0, 1, 2)"})}
}

func (Message) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("key"),
		field.String("conversation_id"),
		field.String("turn_id"),
		field.String("display_group_id").Optional(),
		field.String("attachment_link_id").Optional(),
		field.String("role"),
		field.String("body"),
		field.JSON("composer_content", &composer.Content{}).Optional(),
		field.JSON("model_selection", &composer.ModelSelection{}).Optional(),
		field.String("reply_to").Default(""),
		field.JSON("attachments", json.RawMessage{}).Default(json.RawMessage("[]")),
		field.JSON("attachment", json.RawMessage{}).Optional(),
		field.String("send_key").Default(""),
		field.JSON("knowledge_references", json.RawMessage{}).Optional().Default(json.RawMessage("[]")),
		field.JSON("knowledge_context", json.RawMessage{}).Optional().Default(json.RawMessage("{}")),
		field.Int64("created_at"),
		field.Bool("plan_proposal").Default(false),
		field.String("channel_id").Default("web"),
		field.String("channel_label").Default("Web"),
		field.JSON("channel_source", &wire.InboundSource{}).Optional(),
		field.String("delivery_state").Default(""),
		field.JSON("delegation_receipt", json.RawMessage{}).Optional(),
		field.String("source_agent_id").Default(""),
		field.String("source_name").Default(""),
		field.String("callback").Default(""),
		field.String("question_quote").Default(""),
		field.JSON("question_replies", question.Replies{}).Optional(),
		field.Int64("feedback").Default(0),
		field.Int64("feedback_revision").Default(0),
	}
}

func (Message) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", Conversation.Type).Ref("messages").Field("conversation_id").Unique().Required(),
		edge.To("channel_inputs", ChannelInput.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("clara_message_reactions", ClaraMessageReaction.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("conversation_title_jobs", ConversationTitleJob.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("turn_inputs", TurnInput.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Message) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "turn_id", "id").StorageKey("messages_conversation_turn_files").Annotations(entsql.IndexWhere("role IN ('attachment', 'assistant')")),
		index.Fields("conversation_id", "display_group_id", "id").StorageKey("messages_branch_files").Annotations(entsql.IndexWhere("display_group_id IS NOT NULL AND attachment IS NOT NULL")),
		index.Fields("conversation_id", "id").StorageKey("sidebar_assistant_replies").Annotations(entsql.IndexWhere("role='assistant'"), entsql.DescColumns("sequence")),
		index.Fields("conversation_id", "channel_id", "id").StorageKey("message_channel"),
		index.Fields("conversation_id", "id").StorageKey("messages_conversation"),
		index.Fields("send_key", "conversation_id", "id").StorageKey("messages_send"),
		index.Fields("key").Unique(),
	}
}
