package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Conversation struct {
	ent.Schema
}

func (Conversation) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("conversations")}
}

func (Conversation) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("title"),
		field.Enum("kind").Values("ordinary", "clara"),
		field.Bool("archived").Default(false),
		field.Bool("hide_details").Default(true),
		field.String("cwd").Default("local:///"),
		field.Bool("plan_mode").Default(false),
		field.Bytes("seed").Optional(),
		field.Int64("stream_floor").Default(0),
		field.Int64("updated_at"),
		field.Bool("pinned").Default(false),
		field.String("color").Default("blue"),
		field.Bool("paused").Default(false),
		field.Int64("context_floor").Default(0),
		field.String("model_alias").Default(""),
		field.String("reasoning_effort").Default(""),
		field.String("runtime_mode").Default(""),
		field.String("group_id").Default(""),
		field.Int64("manual_order").Default(0),
		field.String("avatar_path").Default(""),
		field.Bool("queue_paused").Default(false),
		field.Int64("queue_version").Default(0),
		field.Bool("locked").Default(false),
		field.Int64("read_sequence").Default(0),
		field.Bool("temporary").Default(false),
		field.Bool("temporary_personalization").Optional().Nillable().Immutable(),
		field.String("branch_source_id").Default(""),
		field.String("branch_source_title").Default(""),
		field.Int64("branch_after_message_sequence").Default(0),
		field.String("knowledge_space_id").Default(""),
		field.String("knowledge_page_id").Default(""),
		field.JSON("meta", json.RawMessage{}).Optional().Default(json.RawMessage("{}")),
	}
}

func (Conversation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("conversations").Field("account_id").Unique().Required(),
		edge.To("tool_outputs", ToolOutput.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("run_usage", AgentContextRunUsage.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("agent_contexts", AgentContext.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("context_operations", ContextOperation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("conversation_title_jobs", ConversationTitleJob.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("delegations", Delegation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("events", Event.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("goals", Goal.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("messages", Message.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("plans", ConversationPlan.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("question_waits", QuestionWait.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("queue_operations", QueueOperation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("resident_agents", ResidentAgent.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("submissions", Submission.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("runs", Run.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Conversation) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id").Unique().StorageKey("account_clara").Annotations(entsql.IndexWhere("kind = 'clara'")),
		index.Fields("updated_at").StorageKey("temporary_conversations_by_activity").Annotations(entsql.IndexWhere("temporary=TRUE")),
		index.Fields("account_id", "group_id").StorageKey("conversations_account_group"),
		index.Fields("account_id", "updated_at").StorageKey("conversations_account").Annotations(entsql.DescColumns("updated_at")),
		index.Fields("account_id", "knowledge_space_id", "knowledge_page_id").Unique().StorageKey("account_knowledge_conversation").Annotations(entsql.IndexWhere("knowledge_page_id <> ''")),
	}
}
