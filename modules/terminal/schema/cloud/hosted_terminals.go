package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	chat "clara/internal/selected/chat/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// HostedTerminal keeps only the routing and display fields needed by device
// settings. An unlinked row is a durable request to stop a hosted process.
type HostedTerminal struct{ ent.Schema }

func (HostedTerminal) Fields() []ent.Field {
	return []ent.Field{
		field.String("id"),
		field.String("account_id").Immutable(),
		field.String("conversation_id").Optional(),
		field.String("scheme"),
		field.String("alias"),
		field.String("ssh_fingerprint").Default(""),
		field.String("ssh_username").Default(""),
		field.Int("number"),
		field.String("name"),
		field.String("status"),
	}
}

func (HostedTerminal) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("hosted_terminals").Field("account_id").Unique().Required().Immutable(),
		edge.From("conversation", chat.Conversation.Type).Ref("hosted_terminals").Field("conversation_id").Unique(),
	}
}

func (HostedTerminal) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id"), index.Fields("conversation_id")}
}
