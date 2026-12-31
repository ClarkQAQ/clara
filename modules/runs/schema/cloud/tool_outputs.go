package schema

import (
	chat "clara/internal/selected/chat/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ToolOutput keeps large results outside the model window and run checkpoint.
type ToolOutput struct{ ent.Schema }

func (ToolOutput) Fields() []ent.Field {
	return []ent.Field{
		field.String("id"),
		field.String("conversation_id").Immutable(),
		field.Bytes("content").Immutable(),
	}
}

func (ToolOutput) Edges() []ent.Edge {
	return []ent.Edge{edge.From("conversation", chat.Conversation.Type).Ref("tool_outputs").Field("conversation_id").Unique().Required().Immutable()}
}

func (ToolOutput) Indexes() []ent.Index {
	return []ent.Index{index.Fields("conversation_id")}
}
