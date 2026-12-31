package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("hosted_terminals", HostedTerminal.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func ExtendConversation() []ent.Edge {
	return []ent.Edge{
		edge.To("hosted_terminals", HostedTerminal.Type).Annotations(entsql.OnDelete(entsql.SetNull)),
		edge.To("terminal_session", TerminalSession.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
