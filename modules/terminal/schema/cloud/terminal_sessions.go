package schema

import (
	chat "clara/internal/selected/chat/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// TerminalSession stores the windows and their input receipts outside model history.
type TerminalSession struct{ ent.Schema }

func (TerminalSession) Fields() []ent.Field {
	return []ent.Field{field.String("id"), field.String("conversation_id").Unique().Immutable(), field.Bytes("state")}
}

func (TerminalSession) Edges() []ent.Edge {
	return []ent.Edge{edge.From("conversation", chat.Conversation.Type).Ref("terminal_session").Field("conversation_id").Required().Unique().Immutable()}
}
