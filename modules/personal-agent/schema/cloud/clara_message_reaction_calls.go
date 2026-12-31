package schema

import (
	agent "clara/internal/selected/runs/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ClaraMessageReactionCall struct {
	ent.Schema
}

func (ClaraMessageReactionCall) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("clara_message_reaction_calls")}
}

func (ClaraMessageReactionCall) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("run_id"),
		field.String("call_id"),
		field.String("message_id"),
		field.String("emoji"),
	}
}

func (ClaraMessageReactionCall) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("run", agent.Run.Type).Ref("clara_message_reaction_calls").Field("run_id").Unique().Required(),
	}
}

func (ClaraMessageReactionCall) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("run_id", "call_id").Unique(),
	}
}
