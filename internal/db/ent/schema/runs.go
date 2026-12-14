package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Run struct {
	ent.Schema
}

func (Run) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("runs")}
}

func (Run) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("conversation_id"),
		field.Enum("state").Values("queued", "running", "stopping", "completed", "failed", "stopped", "interrupted"),
		field.String("error").Default(""),
		field.Bool("acknowledged").Default(false),
		field.Int64("started_at"),
		field.Int64("finished_at").Default(0),
		field.Bytes("checkpoint").Optional(),
		field.String("model_alias").Default(""),
		field.String("reasoning_effort").Default(""),
		field.String("runtime_mode").Default(""),
		field.Int64("wake_at").Default(0),
		field.Bool("plan_mode").Optional().Nillable(),
		field.String("plan_id").Default(""),
		field.Enum("kind").Values("ordinary", "clara"),
		field.Bool("background_tick").Default(false),
		field.Int64("sequence").Positive().Immutable(),
	}
}

func (Run) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", Conversation.Type).Ref("runs").Field("conversation_id").Unique().Required(),
		edge.To("clara_message_reaction_calls", ClaraMessageReactionCall.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("conversation_title_jobs", ConversationTitleJob.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("resident_retired_runs", ResidentRetiredRun.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("turn_inputs", TurnInput.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("context_usage", AgentContextRunUsage.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Run) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "sequence").Unique(),
		index.Fields("conversation_id").Unique().StorageKey("active_run").Annotations(entsql.IndexWhere("state IN ('queued', 'running', 'stopping')")),
		index.Fields("conversation_id", "finished_at").StorageKey("context_finished_runs").Annotations(entsql.IndexWhere("finished_at>0"), entsql.DescColumns("finished_at")),
	}
}
